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

function decode(params: URLSearchParams) {
  // ruleid: closed-link-filter
  const side = params.get("side") === "buy" ? "buy" : "all";
  // ruleid: closed-link-filter
  const policy = policies.find((item) => item === params.get("policy")) ?? "all";
  // ruleid: closed-link-filter
  if (!params.get("sort")) return {};
  // ruleid: closed-link-filter
  const status = params.getAll("status");
  // ruleid: closed-link-filter
  const direction = params.get("order");
  // ruleid: closed-link-filter
  const mode = params.get("updatedAtMode");
  // ruleid: closed-link-filter
  const hasNotesMatch = params.has("notesMatch");
  // ruleid: closed-link-filter
  const actor = params.get("actorMatch");
  // ruleid: closed-link-filter
  const assetClass = params.get("classMatch");
  // ruleid: closed-link-filter
  const match = params.get(`${key}Match`);
  // ok: closed-link-filter
  const asset = params.get("asset");
  // ok: closed-link-filter
  const code = params.get("code");
  // ruleid: closed-link-filter
  const byKey = params.get(key);
  // ruleid: closed-link-filter
  const numeric = params.get(`${key}Mode`);
  // ruleid: closed-link-filter
  const computed = params.getAll(key + "Mode");
  // ok: closed-link-filter
  const min = params.get(`${key}Min`);
  // ok: closed-link-filter
  const statuses = new Map<string, string>().get("status");
}

function route() {
  const [query] = useSearchParams();
  // ruleid: closed-link-filter
  const source = query.get("source");
  // ruleid: closed-link-filter
  const raw = query.get(name);
  // ruleid: closed-link-filter
  const order = new URLSearchParams(location.search).get("order");
  const lookup = new Map<string, string>();
  // ok: closed-link-filter
  const code = lookup.get("status");
  // ok: closed-link-filter
  const mapped = lookup.get(key);
}
