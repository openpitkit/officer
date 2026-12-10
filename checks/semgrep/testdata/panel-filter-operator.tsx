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

function filters(params) {
  const link = useLinkFilters(params, (reader) => ({
    side: reader.one("side", sides, "all"),
    source: reader.one("source", sources, ""),
    status: reader.one("status", statuses, "all"),
  }));
  const [draft, setDraft] = useState(link.side);
  const [current, setCurrent] = useState(() => link.status);
  const chosen = link.source;
  const [localState, setLocal] = useState(initial);
  const [label, setLabel] = useState(title);
  // ruleid: panel-link-control
  const source = <Select value={chosen || "_all"}><SelectValue /></Select>;
  // ruleid: panel-link-control
  const side = <Segmented value={draft} onChange={setDraft} />;
  // ruleid: panel-filter-operator, panel-link-control
  const delegated = <ListFilters status={current} onStatus={(v) => { if (seed) link.fix("status"); setCurrent(v); }} />;
  // ok: panel-link-control
  const validSource = <Select value={link.invalid("source") ? "" : chosen || "_all"}><SelectValue /></Select>;
  // ok: panel-link-control
  const validSide = <Segmented value={link.invalid("side") ? undefined : draft} onChange={setDraft} />;
  // ok: panel-filter-operator, panel-link-control
  const validDelegated = <ListFilters status={seed && link.invalid("status") ? undefined : current} onStatus={(v) => { if (seed) link.fix("status"); setCurrent(v); }} />;
  // ok: panel-link-control
  const unrelated = <Select value={orderSource}><SelectValue /></Select>;
  // ok: panel-link-control
  const local = <Segmented value={policyFilter} onChange={setPolicyFilter} />;
  // ruleid: panel-filter-operator
  const forwarded = <Filters state={localState} onState={(v) => { if (seed) link.fix("state"); setLocal(v); }} />;
  // ok: panel-filter-operator
  const guarded = <Filters state={link.invalid("state") ? undefined : localState} onState={(v) => { link.fix("state"); setLocal(v); }} />;
  // ok: panel-filter-operator
  const other = <Filters label={label} onLabel={setLabel} onState={(v) => { link.fix("state"); setLocal(v); }} />;
  // ruleid: panel-filter-operator
  const option = <Select value={mode} onValueChange={(v) => { if (problem) link.fix("mode"); setMode(v); }}><SelectValue /></Select>;
  // ruleid: panel-filter-operator
  const choice = <Segmented value={mode} onChange={(v) => { link.fix("mode"); setMode(v); }} />;
  // ok: panel-filter-operator
  const validChoice = <Segmented value={link.invalid("mode") ? undefined : mode} onChange={(v) => { link.fix("mode"); setMode(v); }} />;
  // ruleid: panel-filter-operator
  const count = <NumberRangeFilter operator={countMode} />;
  // ruleid: panel-filter-operator
  const time = <TimeRangeFilter operator={atMode} />;
  // ruleid: panel-filter-operator
  const notes = <TextFilter operator={draft.notesMatch} />;
  // ruleid: panel-filter-operator
  const code = <FilterOperatorSelect value={codeMatch} />;
  // ok: panel-filter-operator
  const valid = <TimeRangeFilter operator={atMode} refused={invalid} />;
  // ok: panel-filter-operator
  const text = <TextFilter operator={draft.notesMatch} refused={invalid} />;
  // ok: panel-filter-operator
  const select = <FilterOperatorSelect value={codeMatch} refused={invalid} />;
}
