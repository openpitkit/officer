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
  AlignJustify,
  Rows2,
  Rows3,
  SlidersHorizontal,
  type LucideIcon,
} from "lucide-react";
import { useId } from "react";
import { useTranslation } from "react-i18next";

import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  useDisplayPreferences,
  type DensityMode,
  type TradeStyle,
} from "@/theme/display-context";
import { cn } from "@/lib/utils";

const DENSITY_OPTIONS: {
  value: DensityMode;
  icon: LucideIcon;
}[] = [
  { value: "comfortable", icon: Rows2 },
  { value: "compact", icon: Rows3 },
  { value: "terminal", icon: AlignJustify },
];

const TRADE_STYLE_OPTIONS: {
  value: TradeStyle;
  hintKey: string;
  swatchClassName: string;
}[] = [
  {
    value: "tape",
    hintKey: "display.tradeStyle.tapeHint",
    swatchClassName: "bg-[#3fb950]",
  },
  {
    value: "ladder",
    hintKey: "display.tradeStyle.ladderHint",
    swatchClassName: "bg-[#4d9fff]",
  },
];

export function DisplaySwitches({ className }: { className?: string }) {
  const { t } = useTranslation();
  const tradeStyleId = useId();
  const { density, tradeStyle, setDensity, setTradeStyle } =
    useDisplayPreferences();
  const label = t("display.label", {
    density: t(`display.density.${density}`),
    style: t(`display.tradeStyle.${tradeStyle}`),
  });

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="outline"
          size="icon"
          className={cn("shrink-0", className)}
          aria-label={label}
          title={label}
        >
          <SlidersHorizontal className="h-4 w-4" aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="max-w-[calc(100vw-1rem)]">
        <DropdownMenuRadioGroup
          aria-label={t("display.density.ariaLabel")}
          value={density}
        >
          <DropdownMenuLabel>{t("display.density.label")}</DropdownMenuLabel>
          {DENSITY_OPTIONS.map(({ value, icon: Icon }) => (
            <DropdownMenuRadioItem
              key={value}
              value={value}
              onSelect={() => setDensity(value)}
            >
              <Icon className="h-3.5 w-3.5" />
              <span>{t(`display.density.${value}`)}</span>
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
        <DropdownMenuSeparator />
        <DropdownMenuRadioGroup
          aria-label={t("display.tradeStyle.ariaLabel")}
          value={tradeStyle}
        >
          <DropdownMenuLabel>{t("display.tradeStyle.label")}</DropdownMenuLabel>
          {TRADE_STYLE_OPTIONS.map(({ value, hintKey, swatchClassName }) => {
            const labelId = `${tradeStyleId}-${value}-label`;
            const hintId = `${tradeStyleId}-${value}-hint`;
            return (
              <DropdownMenuRadioItem
                key={value}
                value={value}
                onSelect={() => setTradeStyle(value)}
                aria-labelledby={labelId}
                aria-describedby={hintId}
              >
                <span
                  aria-hidden="true"
                  className={cn(
                    "h-[var(--dens-swatch)] w-[var(--dens-swatch)] shrink-0 rounded-[2px] shadow-[0_0_0_1px_var(--tag-border)]",
                    swatchClassName,
                  )}
                />
                <span className="flex min-w-0 flex-col">
                  <span id={labelId}>{t(`display.tradeStyle.${value}`)}</span>
                  <span id={hintId} className="text-[0.6875rem] text-muted-lt">
                    {t(hintKey)}
                  </span>
                </span>
              </DropdownMenuRadioItem>
            );
          })}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
