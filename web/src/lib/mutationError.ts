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

import { ApiError } from "@/framework";

export function errMessage(err: unknown): string {
  if (err instanceof ApiError) {
    return err.message;
  }
  return err instanceof Error ? err.message : String(err);
}

export function mutationErrorMessage(
  err: unknown,
  formatUncertain: (message: string) => string,
  isDefinitive: (status: number, code: string) => boolean,
): string {
  const definitiveServerRefusal =
    err instanceof ApiError &&
    err.status !== undefined &&
    isDefinitive(err.status, err.code);
  if (definitiveServerRefusal) {
    return errMessage(err);
  }
  return formatUncertain(
    err instanceof ApiError && err.status !== undefined && err.status >= 500
      ? `HTTP ${err.status}`
      : errMessage(err).replace(/[.。]$/, ""),
  );
}

