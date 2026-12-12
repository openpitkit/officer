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

export type TradingSettingField = {
  key: string;
  labelKey: string;
  kind: "text" | "port" | "optionalInt64";
  placeholderKey?: string;
  hint?: { create?: string; settings: string };
  fixed?: boolean;
};

export const ibConnectionFields: TradingSettingField[] = [
  { key: "host", labelKey: "marketData:settings.host", kind: "text" },
  { key: "port", labelKey: "marketData:settings.port", kind: "port" },
  {
    key: "clientId",
    labelKey: "marketData:settings.clientId",
    kind: "optionalInt64",
    placeholderKey: "marketData:settings.autoClientId",
  },
];
