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

import { forwardRef, type InputHTMLAttributes } from "react";

import { cn } from "@/lib/utils";

import { SecretMask } from "./secret-mask";
import { useTextDraft } from "./useTextDraft";

export type TextInputProps = Omit<
  InputHTMLAttributes<HTMLInputElement>,
  "onChange" | "value"
> & {
  trim: boolean;
  value: string;
  onValueChange: (value: string) => void;
  onChange?: never;
};

type RawInputProps = InputHTMLAttributes<HTMLInputElement> & {
  trim: false;
  onValueChange?: never;
};

const Input = forwardRef<
  HTMLInputElement,
  (TextInputProps | RawInputProps) & { masked?: boolean }
>(
  (
    {
      className,
      masked,
      type = "text",
      trim,
      value,
      onValueChange,
      onChange,
      onBlur,
      ...props
    },
    ref,
  ) => {
    const draft = useTextDraft(
      typeof value === "string" ? value : "",
      trim,
      onValueChange,
    );
    const field = (
      <input
        ref={ref}
        type={type}
        value={onValueChange ? draft.value : value}
        onChange={
          onValueChange ? (event) => draft.change(event.target.value) : onChange
        }
        onBlur={(event) => {
          draft.finish();
          onBlur?.(event);
        }}
        className={cn(
          type === "checkbox"
            ? "accent-[var(--accent)]"
            : [
                "flex h-[var(--dens-field-h)] w-full rounded-card border border-border bg-surface-2 px-[var(--dens-field-px)] py-1 text-[length:var(--dens-field-fz)] text-text",
                "placeholder:text-muted focus-visible:border-border-hover focus-visible:outline-hidden",
                "focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-bg",
              ],
          "disabled:cursor-not-allowed disabled:opacity-50",
          className,
        )}
        {...props}
      />
    );
    return masked === undefined ? (
      field
    ) : (
      <SecretMask masked={masked && draft.value !== ""}>{field}</SecretMask>
    );
  },
);
Input.displayName = "Input";

export { Input };
