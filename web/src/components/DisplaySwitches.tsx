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

import { AlignJustify, Palette, Rows2, Rows3 } from "lucide-react";
import { useContext, useId, type ReactNode } from "react";
import { useTranslation } from "react-i18next";

import {
  Segmented,
  type SegmentedOption,
} from "@/components/data/FilterOperators";
import { TopBarCompactLevel } from "@/components/topbar-context";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  useDisplayPreferences,
  type DensityMode,
  type TradeStyle,
} from "@/theme/display-context";
import { cn } from "@/lib/utils";

const DENSITIES = [
  { value: "comfortable", icon: Rows2 },
  { value: "compact", icon: Rows3 },
  { value: "terminal", icon: AlignJustify },
] as const;

const STYLES = [
  { value: "tape", color: "bg-[#3fb950]" },
  { value: "ladder", color: "bg-[#4d9fff]" },
] as const;

function DisplayGroup<Value extends string>({
  kind,
  label,
  heading,
  options,
  value,
  onChange,
}: {
  kind: "density" | "trade-style";
  label: string;
  heading?: ReactNode;
  options: SegmentedOption<Value>[];
  value: Value;
  onChange: (value: Value) => void;
}) {
  const level = useContext(TopBarCompactLevel);
  const id = useId();
  return (
    <>
      <div
        className={`flex items-center gap-[var(--dens-control-gap)] ${kind}-row`}
      >
        {heading}
        <Segmented
          ariaLabel={label}
          options={options}
          value={value}
          onChange={onChange}
        />
      </div>
      <div className={`display-switch-menu ${kind}-menu`}>
        <DropdownMenu key={level}>
          <DropdownMenuTrigger asChild>
            <Button
              variant="outline"
              size="icon"
              aria-label={label}
              aria-describedby={id}
              title={label}
            >
              {options
                .filter((option) => option.value === value)
                .map((option) => (
                  <span key={option.value} className="inline-flex">
                    {option.icon}
                    <span id={id} className="sr-only">
                      {option.label}
                    </span>
                  </span>
                ))}
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuLabel>{label}</DropdownMenuLabel>
            <DropdownMenuRadioGroup aria-label={label} value={value}>
              {options.map((option) => (
                <DropdownMenuRadioItem
                  key={option.value}
                  value={option.value}
                  onSelect={() => onChange(option.value)}
                  aria-labelledby={`${id}-${option.value}`}
                  aria-describedby={
                    option.title && `${id}-${option.value}-hint`
                  }
                >
                  {option.icon}
                  <span className="flex flex-col">
                    <span id={`${id}-${option.value}`}>{option.label}</span>
                    {option.title && (
                      <span
                        id={`${id}-${option.value}-hint`}
                        className="text-[0.6875rem] text-muted-lt"
                      >
                        {option.title}
                      </span>
                    )}
                  </span>
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </>
  );
}

export function DisplaySwitches({ className }: { className?: string }) {
  const { t } = useTranslation();
  const { density, tradeStyle, setDensity, setTradeStyle } =
    useDisplayPreferences();
  return (
    <div className={cn("flex shrink-0 items-center gap-2", className)}>
      <DisplayGroup<DensityMode>
        kind="density"
        label={t("display.density.ariaLabel")}
        value={density}
        onChange={setDensity}
        options={DENSITIES.map(({ value, icon: Icon }) => ({
          value,
          label: t(`display.density.${value}`),
          icon: <Icon className="size-4" aria-hidden="true" />,
        }))}
      />
      <DisplayGroup<TradeStyle>
        kind="trade-style"
        label={t("display.tradeStyle.ariaLabel")}
        heading={
          <span className="inline-flex items-center gap-[var(--dens-control-gap)] text-[length:var(--dens-control-fz)] font-bold uppercase text-muted">
            <Palette
              className="size-[var(--dens-control-icon)]"
              aria-hidden="true"
            />
            {t("display.tradeStyle.label")}
          </span>
        }
        value={tradeStyle}
        onChange={setTradeStyle}
        options={STYLES.map(({ value, color }) => ({
          value,
          label: t(`display.tradeStyle.${value}`),
          title: t(`display.tradeStyle.${value}Hint`),
          icon: (
            <span
              aria-hidden="true"
              className={cn(
                "size-[var(--dens-swatch)] rounded-[2px] shadow-[0_0_0_1px_var(--tag-border)]",
                color,
              )}
            />
          ),
        }))}
      />
    </div>
  );
}
