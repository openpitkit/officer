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

import { CircleAlert, Info, Users } from "lucide-react";
import { useTranslation } from "react-i18next";

import type { TradingAccessSubject, TradingSnapshot } from "@/api/types";
import { VenueAccessButton } from "@/components/data/RowActions";
import { canOfferVenueAccess } from "@/components/venues";
import { useCan } from "@/framework";

/** Effective access includes disabled connections and counts each connection once. */
function accountVenueAccess(
  snapshot: TradingSnapshot,
  subject: TradingAccessSubject,
  group: string | null,
) {
  let paper = false;
  const live = new Set<string>();
  let inherited = false;
  const connections = new Set<string>();
  for (const connection of snapshot.connections) {
    const own = connection.access.some((grant) =>
      subject.accountGroup !== undefined
        ? grant.accountGroup === subject.accountGroup
        : grant.account === subject.account,
    );
    const fromGroup =
      group !== null &&
      group !== "" &&
      connection.access.some((grant) => grant.accountGroup === group);
    if (!own && !fromGroup) continue;
    connections.add(connection.id);
    inherited ||= !own && fromGroup;
    paper ||= connection.mode === "paper";
    if (connection.mode === "live") live.add(connection.id);
  }
  return {
    count: connections.size,
    mixed: paper && live.size > 0,
    multipleLive: live.size >= 2,
    inherited,
  };
}

/** Dialog notes use the same effective-access summary as the account cell. */
export function AccountTradingAccessWarning({
  snapshot,
  subject,
  group,
}: {
  snapshot: TradingSnapshot;
  subject: TradingAccessSubject;
  group: string | null;
}) {
  const { t } = useTranslation("accounts");
  if (subject.account !== undefined && group === null) return null;
  const { mixed, multipleLive } = accountVenueAccess(snapshot, subject, group);
  if (!mixed && !multipleLive) return null;
  const subjectKey = subject.accountGroup === undefined ? "account" : "group";
  return (
    <>
      {mixed && (
        <TradingAccessNote
          text={t(`mixedTradingAccess.${subjectKey}`)}
          tone="warn"
          showText
        />
      )}
      {multipleLive && (
        <TradingAccessNote
          text={t(`multipleLiveConnections.${subjectKey}`)}
          tone="info"
          showText
        />
      )}
    </>
  );
}

function TradingAccessNote({
  text,
  tone,
  showText,
}: {
  text: string;
  tone: "warn" | "info";
  showText: boolean;
}) {
  const icon = (
    <span
      role="note"
      tabIndex={0}
      title={text}
      aria-label={text}
      className={
        tone === "warn"
          ? "inline-flex shrink-0 text-[var(--warn)]"
          : "inline-flex shrink-0"
      }
    >
      {tone === "warn" ? (
        <CircleAlert size={14} aria-hidden="true" />
      ) : (
        <Info size={12} aria-hidden="true" />
      )}
    </span>
  );
  return showText ? (
    <div className="flex items-center gap-2 text-sm">
      {icon}
      {text}
    </div>
  ) : (
    icon
  );
}

/** Shared venue cell for an account's list row and account screen. */
export function AccountVenueAccess({
  account,
  group,
  snapshot,
  onOpen,
}: {
  account: string;
  group: string;
  snapshot: TradingSnapshot | null;
  onOpen: () => void;
}) {
  const { t } = useTranslation("accounts");
  const can = useCan();
  const summary =
    snapshot === null ? null : accountVenueAccess(snapshot, { account }, group);
  return (
    <div className="flex items-center gap-1">
      <span className="nums text-xs text-muted-lt">
        {summary === null ? "-" : summary.count}
      </span>
      {summary?.inherited && (
        <span
          title={t("inheritedVenueAccess")}
          aria-label={t("inheritedVenueAccess")}
        >
          <Users size={12} aria-hidden="true" />
        </span>
      )}
      {summary?.mixed && (
        <TradingAccessNote
          text={t("mixedTradingAccess.account")}
          tone="warn"
          showText={false}
        />
      )}
      {summary?.multipleLive && (
        <TradingAccessNote
          text={t("multipleLiveConnections.account")}
          tone="info"
          showText={false}
        />
      )}
      {canOfferVenueAccess("account", can) && (
        <span className="ml-auto flex shrink-0">
          <VenueAccessButton title={t("venueAccessTitle")} onClick={onOpen} />
        </span>
      )}
    </div>
  );
}
