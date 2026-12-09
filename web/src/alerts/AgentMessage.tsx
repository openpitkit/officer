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

import { useTranslation } from "react-i18next";

import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/PageStates";
import type { AlertRenderer } from "./registry";

function isAgentMessage(
  value: unknown,
): value is { title: string; text?: string } {
  return (
    typeof value === "object" &&
    value !== null &&
    "title" in value &&
    typeof value.title === "string" &&
    (!("text" in value) || typeof value.text === "string")
  );
}

export const agentMessage: AlertRenderer = {
  badge: (t) => t("alerts:agentMessage.badge"),
  summary: ({ payload }, t) =>
    isAgentMessage(payload)
      ? t("alerts:agentMessage.summary", { title: payload.title })
      : t("alerts:agentMessage.invalid"),
  Detail({ alert, pending, resolve }) {
    const { t } = useTranslation("alerts");
    if (!isAgentMessage(alert.payload))
      return <ErrorBanner message={t("agentMessage.invalid")} />;
    return (
      <div className="flex flex-col gap-3">
        <p className="text-sm">{t("agentMessage.detail")}</p>
        {alert.payload.text && (
          <p dir="auto" className="whitespace-pre-wrap break-words">
            {alert.payload.text}
          </p>
        )}
        {alert.actions.includes("acknowledge") && (
          <Button
            size="sm"
            disabled={pending}
            onClick={() => void resolve("acknowledge", {})}
          >
            {t("common:actions.acknowledge")}
          </Button>
        )}
      </div>
    );
  },
};
