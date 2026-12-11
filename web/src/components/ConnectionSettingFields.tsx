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

import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { NumberStepper } from "@/components/ui/number-stepper";
import { Label } from "@/components/ui/label";
import type { TradingSettingField } from "./connectionSettings";

export function ConnectionSettingFields({
  id,
  fields,
  draft,
  busy,
  onChange,
  existing = false,
  children,
}: {
  id: string;
  fields: TradingSettingField[];
  draft: Record<string, string>;
  busy: boolean;
  onChange: (patch: Record<string, string>) => void;
  existing?: boolean;
  children?: ReactNode;
}) {
  const { t } = useTranslation("trading");
  return (
    <div className="grid gap-3 md:grid-cols-2">
      {fields.map((field) => {
        const fieldId = `${id}-${field.key.replace(/[A-Z]/g, (letter) => `-${letter.toLowerCase()}`)}`;
        const hint = field.hint?.[existing ? "settings" : "create"];
        return (
          <div key={field.key} className="flex flex-col gap-y-2">
            <Label htmlFor={fieldId}>{t(field.labelKey)}</Label>
            {field.kind === "text" ? (
              <Input
                trim={true}
                id={fieldId}
                value={draft[field.key] ?? ""}
                placeholder={
                  field.placeholderKey ? t(field.placeholderKey) : undefined
                }
                readOnly={existing && field.fixed}
                aria-describedby={hint ? `${fieldId}-hint` : undefined}
                onValueChange={(next) => onChange({ [field.key]: next })}
                disabled={busy}
              />
            ) : (
              <NumberStepper
                id={fieldId}
                integerOnly
                min={field.kind === "port" ? "1" : undefined}
                max={field.kind === "port" ? 65535 : undefined}
                value={draft[field.key] ?? ""}
                placeholder={
                  field.placeholderKey ? t(field.placeholderKey) : undefined
                }
                onChange={(value) => onChange({ [field.key]: value })}
                disabled={busy}
              />
            )}
            {hint && (
              <p id={`${fieldId}-hint`} className="text-xs text-muted">
                {t(hint)}
              </p>
            )}
          </div>
        );
      })}
      {children}
    </div>
  );
}
