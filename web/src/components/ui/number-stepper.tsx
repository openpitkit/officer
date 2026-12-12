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
  forwardRef,
  useEffect,
  useId,
  useRef,
  useState,
  type ForwardedRef,
  type InputHTMLAttributes,
} from "react";
import { ChevronDown, ChevronUp, X } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Input } from "@/components/ui/input";
import {
  numberTextRefusal,
  stepValue,
  ungroupDecimalString,
} from "@/lib/numberStep";
import { cn } from "@/lib/utils";

export interface NumberStepperProps extends Omit<
  InputHTMLAttributes<HTMLInputElement>,
  "min" | "onChange" | "value" | "type"
> {
  value: string;
  /** Receives every typed or pasted text, a refused one included, so the
   *  parent must validate it before use. */
  onChange: (value: string) => void;
  /** Lower clamp for stepping; defaults to unbounded for prices and quantities,
   *  and to 0 for other numbers. null removes the lower bound. */
  min?: string | null;
  /** The business value. Prices and asset quantities are signed decimals. */
  valueType?: "price" | "quantity";
  /** Accept unsigned ASCII digits only and step by whole numbers. */
  integerOnly?: boolean;
  /** Clears the field; when set, an inline reset icon shows while non-empty. */
  onClear?: () => void;
  /** Accessible name + tooltip for the inline reset icon. */
  clearLabel?: string;
  /** Classes applied to the inner input; className applies to the wrapper. */
  inputClassName?: string;
  /** The parent's refusal of a text the field itself accepts, such as range
   *  ordering. It is shown under the input and stops the steppers, so a message
   *  about a number the operator may step out of belongs beside the field. */
  customValidity?: string;
}

function assignRef<T>(ref: ForwardedRef<T>, value: T) {
  if (typeof ref === "function") {
    ref(value);
  } else if (ref !== null) {
    ref.current = value;
  }
}

/**
 * Decimal text input with smart +/- controls. The step size scales with the
 * current value's magnitude (see {@link stepValue}); ArrowUp/ArrowDown nudge it
 * too. Prices and quantities accept signs; other fields follow their lower
 * bound. A text the field cannot read as a number stays as typed: it is marked
 * invalid with a message under the input and still goes to onChange, and the
 * parent must not send it. Only the group separators of a pasted number that
 * the panel printed are dropped.
 */
export const NumberStepper = forwardRef<HTMLInputElement, NumberStepperProps>(
  (
    {
      value,
      onChange,
      valueType,
      integerOnly = false,
      min = valueType === undefined ? "0" : null,
      onClear,
      clearLabel,
      customValidity = "",
      disabled,
      className,
      inputClassName,
      onKeyDown,
      "aria-describedby": describedBy,
      "aria-invalid": markedInvalid,
      ...props
    },
    ref,
  ) => {
    const { t } = useTranslation();
    const inputRef = useRef<HTMLInputElement | null>(null);
    const previousValueRef = useRef(value);
    const [draftValue, setDraftValue] = useState(value);
    const acceptsSign =
      !integerOnly &&
      (valueType !== undefined || min === null || min.trim().startsWith("-"));
    const messageId = useId();
    const refusalOf = (text: string) =>
      numberTextRefusal(text, { integerOnly, signed: acceptsSign });
    const validityOf = (text: string) => {
      const refusal = refusalOf(text);
      return refusal === null ? customValidity : t(`filters.${refusal}`);
    };
    const validityMessage = validityOf(draftValue);
    const invalid = validityMessage !== "";

    useEffect(() => {
      if (value !== previousValueRef.current) {
        previousValueRef.current = value;
        setDraftValue(value);
      }
    }, [value]);

    useEffect(() => {
      inputRef.current?.setCustomValidity(validityMessage);
    }, [validityMessage]);

    const nudge = (direction: 1 | -1) => {
      if (invalid) {
        return;
      }
      const next = stepValue(draftValue, direction, { min, integerOnly });
      setDraftValue(next);
      onChange(next);
    };
    const clearable = onClear !== undefined && draftValue !== "" && !disabled;

    return (
      <div className={className}>
        <div className="relative">
          <Input
            trim={false}
            ref={(node) => {
              inputRef.current = node;
              assignRef(ref, node);
            }}
            inputMode={integerOnly ? "numeric" : "decimal"}
            {...props}
            value={draftValue}
            disabled={disabled}
            aria-invalid={invalid ? "true" : markedInvalid}
            aria-describedby={
              [describedBy, invalid && messageId].filter(Boolean).join(" ") ||
              undefined
            }
            className={cn(
              "pr-7 invalid:border-danger",
              clearable && "!pr-12",
              inputClassName,
            )}
            onChange={(e) => {
              const typed = e.target.value;
              const ungrouped = ungroupDecimalString(typed);
              const next = refusalOf(ungrouped) === null ? ungrouped : typed;
              setDraftValue(next);
              e.target.setCustomValidity(validityOf(next));
              onChange(next);
            }}
            onKeyDown={(e) => {
              if (e.key === "ArrowUp") {
                e.preventDefault();
                nudge(1);
                return;
              } else if (e.key === "ArrowDown") {
                e.preventDefault();
                nudge(-1);
                return;
              }
              onKeyDown?.(e);
            }}
          />
          {clearable && (
            <button
              type="button"
              title={clearLabel ?? t("filters.clearField")}
              aria-label={clearLabel ?? t("filters.clearField")}
              tabIndex={-1}
              className="absolute right-7 top-1/2 inline-flex h-5 w-5 -translate-y-1/2 items-center justify-center rounded-badge text-muted transition-colors hover:bg-accent-dim hover:text-accent focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring"
              onMouseDown={(event) => event.preventDefault()}
              onClick={() => {
                setDraftValue("");
                inputRef.current?.setCustomValidity("");
                onClear();
              }}
            >
              <X className="h-3 w-3" aria-hidden="true" />
            </button>
          )}
          <div className="absolute right-0 top-0 flex h-full w-6 flex-col overflow-hidden rounded-r-card border-l border-border">
            <button
              type="button"
              tabIndex={-1}
              aria-label={t("actions.increment")}
              disabled={disabled}
              onClick={() => nudge(1)}
              className="flex flex-1 items-center justify-center text-muted-lt transition-colors hover:bg-surface-hover hover:text-accent disabled:opacity-50"
            >
              <ChevronUp className="h-3 w-3" />
            </button>
            <button
              type="button"
              tabIndex={-1}
              aria-label={t("actions.decrement")}
              disabled={disabled}
              onClick={() => nudge(-1)}
              className="flex flex-1 items-center justify-center border-t border-border text-muted-lt transition-colors hover:bg-surface-hover hover:text-accent disabled:opacity-50"
            >
              <ChevronDown className="h-3 w-3" />
            </button>
          </div>
        </div>
        {invalid && (
          // No width of its own, so a long message wraps instead of widening
          // a field that is sized by its content.
          <p
            id={messageId}
            className="mt-1 w-0 min-w-full text-[0.6875rem] text-[var(--danger)]"
          >
            {validityMessage}
          </p>
        )}
      </div>
    );
  },
);
NumberStepper.displayName = "NumberStepper";
