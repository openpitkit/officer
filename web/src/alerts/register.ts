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

import { Bell } from "lucide-react";
import { createElement } from "react";

import { registerNav } from "@/framework/registries/nav";
import {
  summary as accountBlockedSummary,
  Detail as AccountBlockedDetail,
} from "./AccountBlockedAlert";
import { agentMessage } from "./AgentMessage";
import { AlertsLauncher } from "./AlertsLauncher";
import { registerAlertRenderer } from "./registry";
import {
  mixedTradingAccess,
  multipleLiveConnections,
} from "./TradingAccessAlert";
import {
  summary as orderReviewSummary,
  Detail as OrderReviewDetail,
} from "./OrderReviewAlert";

/** Standalone registration stays separate from shared Officer defaults. */
export function registerAlerts(): void {
  registerAlertRenderer("agent_message", agentMessage);
  registerAlertRenderer("order_awaiting_review", {
    summary: orderReviewSummary,
    Detail: OrderReviewDetail,
  });
  registerAlertRenderer("account_blocked", {
    summary: accountBlockedSummary,
    Detail: AccountBlockedDetail,
  });
  registerAlertRenderer("mixed_trading_access", mixedTradingAccess);
  registerAlertRenderer("multiple_live_connections", multipleLiveConnections);
  registerNav({
    id: "actionable-alerts",
    to: "#alerts",
    labelKey: "alerts:title",
    icon: Bell,
    section: "footer",
    order: 0,
    render: () => createElement(AlertsLauncher),
  });
}
