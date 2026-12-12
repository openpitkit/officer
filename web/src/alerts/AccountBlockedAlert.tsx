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

import type { TFunction } from "i18next";
import type { ComponentProps } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

import { accountScope } from "@/lib/accountScope";
import { ErrorBanner } from "@/components/PageStates";
import { Button } from "@/components/ui/button";
import type { ActionableAlert, AlertRenderer } from "./registry";

function blockPayload(alert: ActionableAlert) {
  const payload = alert.payload;
  if (
    typeof payload !== "object" ||
    payload === null ||
    !("account" in payload) ||
    typeof payload.account !== "string" ||
    !payload.account ||
    !("reason" in payload) ||
    typeof payload.reason !== "string" ||
    ("details" in payload && typeof payload.details !== "string")
  ) {
    return null;
  }
  return {
    account: payload.account,
    reason: payload.reason,
    details: "details" in payload ? (payload.details as string) : "",
  };
}

// eslint-disable-next-line react-refresh/only-export-components -- The summary shares payload validation with the detail.
export function summary(alert: ActionableAlert, t: TFunction): string {
  const payload = blockPayload(alert);
  return payload === null
    ? t("alerts:accountBlocked.invalid")
    : t("alerts:accountBlocked.title", { account: payload.account });
}

export function Detail({
  alert,
  pending,
  resolve,
}: ComponentProps<AlertRenderer["Detail"]>) {
  const { t } = useTranslation("alerts");
  const navigate = useNavigate();
  const payload = blockPayload(alert);
  if (payload === null) {
    return <ErrorBanner message={t("accountBlocked.invalid")} />;
  }
  const { account, reason, details } = payload;
  return (
    <div className="flex flex-col gap-3 text-sm">
      <p>{t("accountBlocked.detail", { account })}</p>
      <div>
        <p className="text-xs text-muted">
          {t("accounts:blockDetails.reason")}
        </p>
        <p className="whitespace-pre-wrap break-words">
          {reason || t("accounts:blockDetails.noReason")}
        </p>
        {details && (
          <p className="whitespace-pre-wrap break-words">{details}</p>
        )}
      </div>
      <div className="flex gap-2">
        <Button
          size="sm"
          onClick={() =>
            navigate(
              accountScope().showsAccounts
                ? `/accounts?code=${encodeURIComponent(account)}&codeMatch=exact`
                : "/accounts",
            )
          }
        >
          {t("accountBlocked.openAccount")}
        </Button>
        {alert.actions.includes("close") && (
          <Button
            size="sm"
            disabled={pending}
            onClick={() => void resolve("close", {})}
          >
            {t("common:actions.close")}
          </Button>
        )}
      </div>
    </div>
  );
}
