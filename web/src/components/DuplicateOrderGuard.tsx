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

import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";

import { invalid, isRecord } from "@/api/decode";
import { usePolling } from "@/api/usePolling";
import { ErrorBanner, ErrorState, StaleState } from "@/components/PageStates";
import { Button } from "@/components/ui/button";
import { NumberStepper } from "@/components/ui/number-stepper";
import { useApiClient, useCan } from "@/framework";

type Limit =
  | { enabled: false }
  | { enabled: true; threshold: number; windowMs: number };

function positiveInteger(value: unknown, max: number): value is number {
  return (
    typeof value === "number" &&
    Number.isSafeInteger(value) &&
    value >= 1 &&
    value <= max
  );
}

function readLimit(value: unknown): Limit {
  if (isRecord(value)) {
    if (
      value.enabled === false &&
      !("threshold" in value) &&
      !("windowMs" in value)
    )
      return { enabled: false };
    if (
      value.enabled === true &&
      positiveInteger(value.threshold, 2147483647) &&
      positiveInteger(value.windowMs, 9223372036854)
    ) {
      return {
        enabled: true,
        threshold: value.threshold,
        windowMs: value.windowMs,
      };
    }
  }
  throw invalid(
    "Duplicate order limit",
    "body",
    "must be an explicit limit or disabled",
  );
}

/** The realm guard is shared by all accounts, independent of list filters. */
export function DuplicateOrderGuard() {
  const { t } = useTranslation("policies");
  const { t: tc } = useTranslation("common");
  const client = useApiClient();
  const can = useCan();
  const url = client.baseUrl + "/limits/duplicate-orders";
  const fetchLimit = useCallback(
    async (signal: AbortSignal) =>
      readLimit(await client.request(url, { signal })),
    [client, url],
  );
  const { load, reload } = usePolling(fetchLimit);
  const [draft, setDraft] = useState<{
    threshold: string;
    windowMs: string;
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
  const save = async (replacement: Limit) => {
    setBusy(true);
    setError(null);
    try {
      readLimit(
        await client.request(url, { method: "PUT", body: replacement }),
      );
      setDraft(null);
      reload();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };
  const threshold = Number(draft?.threshold);
  const windowMs = Number(draft?.windowMs);
  const valid =
    positiveInteger(threshold, 2147483647) &&
    positiveInteger(windowMs, 9223372036854);
  return (
    <section
      aria-label={t("duplicateOrders.title")}
      className="flex flex-col gap-2 rounded-card border border-border p-3 text-xs"
    >
      <StaleState load={load} reload={reload} />
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="font-medium">{t("duplicateOrders.title")}</h2>
        <span className="text-muted-lt">
          {limit.enabled
            ? t("duplicateOrders.active", {
                threshold: limit.threshold,
                window: limit.windowMs,
              })
            : t("duplicateOrders.off")}
        </span>
        {can("limits.duplicate-orders.put") && draft === null && (
          <Button
            size="sm"
            variant="outline"
            className="ml-auto"
            onClick={() => {
              setDraft({
                threshold: limit.enabled ? String(limit.threshold) : "",
                windowMs: limit.enabled ? String(limit.windowMs) : "",
              });
            }}
          >
            {limit.enabled ? tc("actions.edit") : t("duplicateOrders.set")}
          </Button>
        )}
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
          <div className="flex flex-wrap items-end gap-2">
            {(["threshold", "windowMs"] as const).map((key) => {
              const label =
                key === "threshold"
                  ? t("duplicateOrders.threshold")
                  : t("duplicateOrders.window");
              return (
                <div key={key} className="flex flex-col gap-1">
                  <label htmlFor={"duplicate-" + key}>{label}</label>
                  <NumberStepper
                    id={"duplicate-" + key}
                    integerOnly
                    required
                    min="1"
                    disabled={busy}
                    value={draft[key]}
                    onChange={(value) => setDraft({ ...draft, [key]: value })}
                  />
                </div>
              );
            })}
            <Button size="sm" type="submit" disabled={!valid || busy}>
              {tc("actions.save")}
            </Button>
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
            {limit.enabled && (
              <Button
                size="sm"
                type="button"
                variant="outline"
                disabled={busy}
                onClick={() => void save({ enabled: false })}
              >
                {t("duplicateOrders.disable")}
              </Button>
            )}
          </div>
          {error && <ErrorBanner message={error} />}
        </form>
      )}
    </section>
  );
}
