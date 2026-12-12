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

import type { ReactNode } from "react";

import { SECRET_MASK } from "@/lib/secretMask";
import { cn } from "@/lib/utils";

/** The native control keeps its real selection, autofill and paste behavior. */
export function SecretMask({
  children,
  masked,
  multiline = false,
}: {
  children: ReactNode;
  masked: boolean;
  multiline?: boolean;
}) {
  return (
    <div
      className={cn(
        "relative min-w-0 flex-1",
        masked &&
          "[&>*:first-child]:text-transparent! [&>*:first-child]:caret-transparent [&>*:first-child]:[-webkit-text-fill-color:transparent] [&>*:first-child]:selection:bg-transparent [&>*:first-child]:overflow-hidden",
      )}
    >
      {children}
      {masked && (
        <span
          aria-hidden="true"
          className={cn(
            "pointer-events-none absolute inset-x-2 overflow-hidden whitespace-nowrap font-mono",
            multiline ? "top-2" : "top-1/2 -translate-y-1/2",
          )}
        >
          {SECRET_MASK}
        </span>
      )}
    </div>
  );
}
