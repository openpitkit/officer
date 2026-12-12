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

import { useState } from "react";
import { useTranslation } from "react-i18next";

import {
  isDuplicateThreshold,
  useDuplicateOrderLimit,
  type DuplicateOrderLimit,
} from "@/api/duplicateOrderLimit";
import { DurationPicker } from "@/components/DurationPicker";
import { ErrorBanner, ErrorState, StaleState } from "@/components/PageStates";
import { Button } from "@/components/ui/button";
import { NumberStepper } from "@/components/ui/number-stepper";
import { VideoGuideButton } from "@/components/video/VideoGuideButton";
import { useCan } from "@/framework";
import {
  durationToWindowMs,
  windowMsToDuration,
} from "@/framework/api/windowDuration";
import { isUnsignedIntegerEdit } from "@/lib/numberStep";

function validateWindow(value: string) {
  return durationToWindowMs(value) === null ? "duration.invalid" : null;
}

/** Keeps a button at the lower edge of the fields in its line: no taller than a
 *  label with its field, whatever messages the fields show below. */
const besideField = "flex max-h-[calc(1.25rem+var(--dens-field-h))] items-end";

/** The realm guard is shared by all accounts, independent of list filters. */
export function DuplicateOrderGuard() {
  const { t } = useTranslation("policies");
  const { t: tc } = useTranslation("common");
  const can = useCan();
  const { load, reload, save: put } = useDuplicateOrderLimit();
  const [draft, setDraft] = useState<{
    threshold: string;
    window: string;
  } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  if (load.state === "loading") return null;
  if (load.state === "error")
    return (
      <ErrorState
        title={t("duplicateOrders.loadError")}
        message={load.error}
        onRetry={reload}
      />
    );
  const limit = load.data;
  const save = async (replacement: DuplicateOrderLimit) => {
    setBusy(true);
    setError(null);
    try {
      await put(replacement);
      setDraft(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };
  const threshold = Number(draft?.threshold);
  const windowMs = draft && durationToWindowMs(draft.window);
  const valid =
    draft !== null &&
    isUnsignedIntegerEdit(draft.threshold) &&
    isDuplicateThreshold(threshold) &&
    windowMs !== null;
  return (
    <section
      aria-label={t("duplicateOrders.title")}
      className="flex flex-col gap-2 rounded-card border border-border p-3 text-xs"
    >
      <StaleState load={load} reload={reload} />
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="font-medium">{t("duplicateOrders.title")}</h2>
        <span>{t("duplicateOrders.scope")}</span>
        <span className="text-muted-lt">
          {limit.enabled
            ? t("duplicateOrders.active", {
                threshold: limit.threshold,
                previous: limit.threshold - 1,
                window: windowMsToDuration(limit.windowMs),
              })
            : t("duplicateOrders.off")}
        </span>
        <div className="ml-auto flex items-center gap-2">
          {can("limits.duplicate-orders.put") && draft === null && (
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                setDraft({
                  threshold: limit.enabled ? String(limit.threshold) : "",
                  window: limit.enabled
                    ? windowMsToDuration(limit.windowMs)
                    : "",
                });
              }}
            >
              {limit.enabled ? tc("actions.edit") : t("duplicateOrders.set")}
            </Button>
          )}
          <VideoGuideButton video="duplicateOrders" />
        </div>
      </div>
      {can("limits.duplicate-orders.put") && draft !== null && (
        <form
          className="flex flex-col gap-2"
          onSubmit={(event) => {
            event.preventDefault();
            if (valid && !busy)
              void save({ enabled: true, threshold, windowMs });
          }}
        >
          <p className="text-muted-lt">{t("duplicateOrders.hint")}</p>
          <div className="flex flex-wrap gap-2">
            <div className="flex flex-col gap-1">
              <label htmlFor="duplicate-threshold">
                {t("duplicateOrders.threshold")}
              </label>
              <NumberStepper
                id="duplicate-threshold"
                integerOnly
                required
                min="2"
                disabled={busy}
                value={draft.threshold}
                onChange={(value) => setDraft({ ...draft, threshold: value })}
              />
            </div>
            <div className="flex flex-col gap-1">
              <label htmlFor="duplicate-window">
                {t("duplicateOrders.window")}
              </label>
              <DurationPicker
                id="duplicate-window"
                value={draft.window}
                disabled={busy}
                validate={validateWindow}
                onChange={(value) => setDraft({ ...draft, window: value })}
              />
            </div>
            <div className={besideField}>
              <Button size="sm" type="submit" disabled={!valid || busy}>
                {tc("actions.save")}
              </Button>
            </div>
            <div className={besideField}>
              <Button
                size="sm"
                type="button"
                variant="outline"
                disabled={busy}
                onClick={() => {
                  setDraft(null);
                  setError(null);
                }}
              >
                {tc("actions.cancel")}
              </Button>
            </div>
            {limit.enabled && (
              <div className={besideField}>
                <Button
                  size="sm"
                  type="button"
                  variant="outline"
                  disabled={busy}
                  onClick={() => void save({ enabled: false })}
                >
                  {t("duplicateOrders.disable")}
                </Button>
              </div>
            )}
          </div>
          {error && <ErrorBanner message={error} />}
        </form>
      )}
    </section>
  );
}
