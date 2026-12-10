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

import { useState, type ComponentProps } from "react";
import { useTranslation } from "react-i18next";

import { RevealButton } from "@/components/RevealButton";
import {
  PASSWORD_MAX_LENGTH,
  PASSWORD_MIN_LENGTH,
  passwordLength,
  passwordIssues,
} from "@/framework/password";

import { TextField } from "@/components/TextField";

type PasswordField = Pick<
  ComponentProps<typeof TextField>,
  "ref" | "id" | "label" | "value" | "onChange" | "error"
>;

/** A controlled new-password pair; the form owns validation and its timing. */
export function PasswordPairFields({
  password,
  repeat,
  disabled,
  revealed,
  check = password.value !== "",
  identities,
  verbatim = true,
}: {
  password: PasswordField;
  repeat: PasswordField;
  disabled: boolean;
  revealed?: boolean;
  identities?: readonly string[];
  check?: boolean;
  verbatim?: boolean;
}) {
  const { t } = useTranslation("validation");
  const [shown, setShown] = useState(false);
  const type = (revealed ?? shown) ? "text" : "password";
  const [refused, setRefused] = useState<string | null>(null);
  const issues = check ? passwordIssues(password.value, identities) : [];
  const reasons = issues
    .map((issue) =>
      t(`password.${issue}`, {
        length: passwordLength(password.value),
        min: PASSWORD_MIN_LENGTH,
        max: PASSWORD_MAX_LENGTH,
      }),
    )
    .join(" ");
  function edit(field: PasswordField, value: string) {
    if (/\p{White_Space}/u.test(value)) {
      setRefused(field.id);
      return;
    }
    setRefused(null);
    field.onChange(value);
  }
  return (
    <div className="grid gap-3 sm:grid-cols-2">
      <TextField
        {...password}
        onChange={(value) => edit(password, value)}
        error={
          refused === password.id
            ? t("password.whitespace")
            : (password.error ?? (reasons || undefined))
        }
        trim={false}
        type={type}
        autoComplete="new-password"
        verbatim={verbatim}
        disabled={disabled}
      />
      <TextField
        {...repeat}
        onChange={(value) => edit(repeat, value)}
        error={refused === repeat.id ? t("password.whitespace") : repeat.error}
        trim={false}
        type={type}
        autoComplete="new-password"
        verbatim={verbatim}
        disabled={disabled}
      />
      {revealed === undefined && (
        <RevealButton
          shown={shown}
          onToggle={() => setShown(!shown)}
          disabled={disabled}
          variant="ghost"
        />
      )}
    </div>
  );
}
