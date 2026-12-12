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
import { useAccountMode } from "@/api/accountMode";
import { AccountModePanel } from "@/components/AccountModeChoice";
import { AccountPnlResetSchedule } from "@/components/AccountPnlReset";
import { type RouteId, useCan, useOfficerApi } from "@/framework";
import { accountScope } from "@/lib/accountScope";

/** Whether the P&L reset schedule section is shown: the host offers the
 *  reset and the schedule read is allowed (the same checks the section and
 *  `AccountPnlResetSchedule` use). */
function showsPnlResetSchedule(can: (routeId: RouteId) => boolean): boolean {
  return (
    accountScope().accountPnlReset && can("account-pnl-reset-schedule.get")
  );
}

/** Whether the settings view has any section to show; the pages show their
 *  settings tab by it. */
// eslint-disable-next-line react-refresh/only-export-components -- Predicate beside the component whose sections it mirrors.
export function hasAccountSettings(
  can: (routeId: RouteId) => boolean,
): boolean {
  return can("account-mode.get") || showsPnlResetSchedule(can);
}

/** Account mode and the host's optional daily P&L reset settings. */
export function AccountManagementSettings() {
  const { t } = useTranslation("service");
  const can = useCan();
  const canRead = can("account-mode.get");
  const poll = useAccountMode(canRead);
  const { restartService } = useOfficerApi();
  return (
    <div className="flex w-full max-w-xl flex-col gap-y-6">
      {canRead && (
        <section className="flex flex-col gap-y-4">
          <h2 className="text-sm font-medium">{t("accountMode.title")}</h2>
          <AccountModePanel
            poll={poll}
            restart={restartService}
            disabled={false}
            onSaved={poll.reload}
          />
        </section>
      )}
      {showsPnlResetSchedule(can) && <AccountPnlResetSchedule />}
    </div>
  );
}
