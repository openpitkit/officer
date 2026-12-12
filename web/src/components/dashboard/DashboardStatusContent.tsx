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

import { Loader2 } from "lucide-react";
import type { ReactNode } from "react";

import { CompactStaleState } from "@/components/PageStates";
import { CardTitle } from "@/components/ui/card";
// Relative, for the reason DashboardStatusCard gives.
import type { LoadState } from "../../api/usePolling";
import { DashboardNote } from "./DashboardNote";

/**
 * The line of a dashboard status card: the title, then the source's loading,
 * stale or error state and the loaded content. Internal to the panel; the
 * caller lays the line out.
 */
export function DashboardStatusContent<T>({
  title,
  load,
  children,
}: {
  title: string;
  load: LoadState<T>;
  children: (data: T) => ReactNode;
}) {
  return (
    <>
      <CardTitle className="shrink-0">{title}</CardTitle>
      {load.state === "loading" && (
        <Loader2 className="h-3.5 w-3.5 animate-spin text-muted" />
      )}
      <CompactStaleState load={load} />
      {load.state === "error" && <DashboardNote>{load.error}</DashboardNote>}
      {load.state === "ready" && children(load.data)}
    </>
  );
}
