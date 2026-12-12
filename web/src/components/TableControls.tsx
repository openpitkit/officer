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

import { useId, useState } from "react";
import {
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ChevronsLeft,
  ChevronsRight,
  Download,
  File,
} from "lucide-react";
import { useTranslation } from "react-i18next";

import type { BusinessCsvEntity, BusinessCsvExportFilters } from "@/api/types";
import { BusinessCsvExportDialog } from "@/components/BusinessCsvDialogs";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { isUnsignedIntegerEdit } from "@/lib/numberStep";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { useCan } from "@/framework";
import { MAX_DECIMAL_PLACES } from "@/i18n/format";
import { useTablePageSizes } from "@/lib/tablePageSize";
import { cn } from "@/lib/utils";
import { useDisplayPreferences } from "@/theme/display-context";

/** Controls for a zero-based page, with an optional known total. */
export interface TablePaginationProps {
  canNext: boolean;
  canPrevious: boolean;
  knownTotalPages?: number;
  onNext: () => void;
  onPage?: (page: number) => void;
  onPrevious: () => void;
  page: number;
}

/** Render navigation for a paged list. */
export function TablePagination({
  canNext,
  canPrevious,
  knownTotalPages,
  onNext,
  onPage,
  onPrevious,
  page,
}: TablePaginationProps) {
  const { t } = useTranslation("common");
  const [pageDraft, setPageDraft] = useState("");
  if (!canPrevious && !canNext) {
    return null;
  }
  const currentPage = page + 1;
  const hasKnownTotal = knownTotalPages !== undefined;
  const canGoToKnownLast =
    knownTotalPages !== undefined && currentPage < knownTotalPages;
  const visiblePageItems = (() => {
    if (knownTotalPages === undefined) {
      return [];
    }
    const total = knownTotalPages;
    const pages = new Set<number>([1, currentPage, total]);
    if (total <= 7) {
      for (let p = 1; p <= total; p += 1) {
        pages.add(p);
      }
    } else {
      for (let p = currentPage - 1; p <= currentPage + 1; p += 1) {
        if (p >= 1 && p <= total) {
          pages.add(p);
        }
      }
    }
    const sorted = Array.from(pages).sort((a, b) => a - b);
    return sorted.flatMap((visiblePage, index) => {
      const previous = sorted[index - 1];
      if (previous !== undefined && visiblePage - previous > 1) {
        return [`gap-${previous}-${visiblePage}`, visiblePage] as const;
      }
      return [visiblePage] as const;
    });
  })();
  const pageLabel =
    knownTotalPages === undefined
      ? t("table.pagination.pageOfUnknown", { page: currentPage })
      : t("table.pagination.pageOf", {
          page: currentPage,
          pages: knownTotalPages,
        });
  const jump = (nextPage: number) => {
    if (!onPage) {
      return;
    }
    const bounded =
      knownTotalPages === undefined
        ? Math.max(1, nextPage)
        : Math.min(Math.max(1, nextPage), knownTotalPages);
    onPage?.(bounded - 1);
  };
  return (
    <div className="flex flex-wrap items-center justify-end gap-1.5">
      <span className="px-1 text-xs text-muted-lt">{pageLabel}</span>
      {hasKnownTotal && onPage && (
        <Button
          type="button"
          variant="outline"
          size="icon"
          onClick={() => jump(1)}
          disabled={!canPrevious}
          aria-label={t("table.pagination.first")}
        >
          <ChevronsLeft className="h-3.5 w-3.5" />
        </Button>
      )}
      <Button
        type="button"
        variant="outline"
        size="icon"
        onClick={onPrevious}
        disabled={!canPrevious}
        aria-label={t("table.pagination.previous")}
      >
        <ChevronLeft className="h-3.5 w-3.5" />
      </Button>
      {hasKnownTotal &&
        onPage &&
        visiblePageItems.map((visiblePage) =>
          typeof visiblePage === "number" ? (
            <Button
              key={visiblePage}
              type="button"
              variant={visiblePage === currentPage ? "default" : "outline"}
              size="sm"
              className="min-w-8 px-2"
              onClick={() => jump(visiblePage)}
              aria-label={t("table.pagination.goToPage", {
                page: visiblePage,
              })}
            >
              {visiblePage}
            </Button>
          ) : (
            <span
              key={visiblePage}
              aria-hidden="true"
              className="px-1 text-xs text-muted-lt"
            >
              …
            </span>
          ),
        )}
      <Button
        type="button"
        variant="outline"
        size="icon"
        onClick={onNext}
        disabled={!canNext}
        aria-label={t("table.pagination.next")}
      >
        <ChevronRight className="h-3.5 w-3.5" />
      </Button>
      {hasKnownTotal && onPage && (
        <>
          <Button
            type="button"
            variant="outline"
            size="icon"
            onClick={() => jump(knownTotalPages)}
            disabled={!canGoToKnownLast}
            aria-label={t("table.pagination.last")}
          >
            <ChevronsRight className="h-3.5 w-3.5" />
          </Button>
          <Input
            trim={false}
            type="text"
            inputMode="numeric"
            value={pageDraft}
            onChange={(event) => {
              if (isUnsignedIntegerEdit(event.target.value)) {
                setPageDraft(event.target.value);
              } else {
                event.currentTarget.value = pageDraft;
              }
            }}
            min={1}
            max={knownTotalPages}
            className="h-8 w-14 text-xs"
            aria-label={t("table.pagination.goToPageInput")}
            placeholder={t("table.pagination.goToPagePlaceholder")}
            onKeyDown={(event) => {
              if (event.key !== "Enter") {
                return;
              }
              const value = Number(event.currentTarget.value);
              if (Number.isInteger(value) && value > 0) {
                jump(value);
              }
              setPageDraft("");
            }}
          />
        </>
      )}
    </div>
  );
}

/** Accessible labels and selection for the standard page sizes. */
export interface PageSizeSelectProps {
  ariaLabel: string;
  onChange: (value: number) => void;
  rowCountLabel: (count: number) => string;
  value: number;
}

/** Select the number of rows displayed per page. */
export function PageSizeSelect({
  ariaLabel,
  onChange,
  rowCountLabel,
  value,
}: PageSizeSelectProps) {
  const pageSizes = useTablePageSizes();
  return (
    <Select value={String(value)} onValueChange={(v) => onChange(Number(v))}>
      <SelectTrigger
        className="h-8 w-16 text-xs tabular-nums"
        aria-label={ariaLabel}
      >
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {pageSizes.map((n) => (
          <SelectItem key={n} value={String(n)} aria-label={rowCountLabel(n)}>
            {n}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

const DECIMAL_PLACES = Array.from(
  { length: MAX_DECIMAL_PLACES + 1 },
  (_, places) => String(places),
);

/** Choose the digits that every table of the panel shows after the point of a
 *  decimal. The menu stays open, so both of its settings can be set at once. */
export function DecimalsMenu() {
  const { t } = useTranslation("common");
  const { decimals, setDecimals } = useDisplayPreferences();
  const { places, hideZeros } = decimals;
  const changed = places !== null || hideZeros;
  const hintId = useId();
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className={cn(changed && "text-accent")}
        >
          {places === null
            ? t(
                hideZeros
                  ? "table.decimals.triggerAllNoZeros"
                  : "table.decimals.triggerAll",
              )
            : t(
                hideZeros
                  ? "table.decimals.triggerNoZeros"
                  : "table.decimals.trigger",
                { places },
              )}
          <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="end"
        className="max-h-(--radix-dropdown-menu-content-available-height) max-w-64 overflow-y-auto"
      >
        <DropdownMenuLabel>{t("table.decimals.heading")}</DropdownMenuLabel>
        <p id={hintId} className="px-2 pb-1.5 text-xs text-muted-lt">
          {t("table.decimals.hint")}
        </p>
        <DropdownMenuRadioGroup
          aria-label={t("table.decimals.heading")}
          aria-describedby={hintId}
          value={places === null ? "all" : String(places)}
          onValueChange={(value) =>
            setDecimals({
              places: value === "all" ? null : Number(value),
              hideZeros,
            })
          }
          className="max-h-56 overflow-y-auto"
        >
          {["all", ...DECIMAL_PLACES].map((value) => (
            <DropdownMenuRadioItem
              key={value}
              value={value}
              className="nums"
              onSelect={(event) => event.preventDefault()}
            >
              {value === "all" ? t("table.decimals.all") : value}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
        <DropdownMenuSeparator />
        <DropdownMenuCheckboxItem
          checked={hideZeros}
          onCheckedChange={(checked) =>
            setDecimals({ places, hideZeros: checked })
          }
          onSelect={(event) => event.preventDefault()}
        >
          {t("table.decimals.hideZeros")}
        </DropdownMenuCheckboxItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export function CsvTransferMenu({
  exports,
}: {
  exports?: {
    entity: BusinessCsvEntity;
    filters?: BusinessCsvExportFilters;
    label: string;
  }[];
}) {
  const { t } = useTranslation("common");
  const canExport = useCan()("business-csv.export.post");
  const exportItems = exports ?? [];
  const [exportIndex, setExportIndex] = useState<number | null>(null);
  if (exportItems.length === 0 || !canExport) {
    return null;
  }
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="outline"
            size="sm"
            aria-label={t("businessCsv.menu.ariaLabel")}
          >
            <File className="h-3.5 w-3.5" />
            {t("businessCsv.menu.trigger")}
            <ChevronDown className="h-3.5 w-3.5" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          {exportItems.map((item, index) => (
            <DropdownMenuItem
              key={`${item.entity}-${item.label}`}
              onSelect={() => setExportIndex(index)}
            >
              <Download className="h-3.5 w-3.5" />
              {item.label}
            </DropdownMenuItem>
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
      {exportItems.map((item, index) => (
        <BusinessCsvExportDialog
          key={`${item.entity}-${item.label}`}
          entity={item.entity}
          filters={item.filters}
          open={exportIndex === index}
          onOpenChange={(open) => setExportIndex(open ? index : null)}
          trigger={() => null}
        />
      ))}
    </>
  );
}
