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

function controls(value, onChange) {
  // ruleid: shared-panel-text-controls
  const stillText = <input contentEditable={false} />;
  // ruleid: shared-panel-text-controls
  const raw = <input value={value} onChange={onChange} />;
  // ruleid: shared-panel-text-controls
  const password = <input type="password" />;
  // ruleid: shared-panel-text-controls
  const rawText = <textarea value={value} />;
  // ruleid: shared-panel-text-controls
  const multiline = <textarea>{value}</textarea>;
  // ok: shared-panel-text-controls
  const toggle = <input type="checkbox" />;
  // ok: shared-panel-text-controls
  const file = <input type="file" />;
  // ok: shared-panel-text-controls
  const radio = <input type="radio" />;
  // ruleid: shared-panel-text-controls
  const factory = createElement("input", { value, onChange });
  // ruleid: shared-panel-text-controls
  const qualified = React.createElement("textarea", { value });
  // ruleid: shared-panel-text-controls
  const editor = createElement("div", { contentEditable: true });
  // ruleid: shared-panel-text-controls
  const qualifiedEditor = React.createElement("div", { contentEditable: true });
  // ok: shared-panel-text-controls
  const disabled = createElement("div", { contentEditable: false });
  // ok: shared-panel-text-controls
  const locked = React.createElement("div", { contentEditable: "false" });
  // ruleid: shared-panel-text-controls
  const editable = <div contentEditable>{value}</div>;
  // ruleid: shared-panel-text-controls
  const explicit = <div contentEditable={true} />;
  // ruleid: shared-panel-text-controls
  const conditional = <span contentEditable={enabled}>{value}</span>;
  // ok: shared-panel-text-controls
  const fixed = <div contentEditable={false}>{value}</div>;
  // ok: shared-panel-text-controls
  const readOnly = <div contentEditable="false" />;
  // ok: shared-panel-text-controls
  const copy = document.createElement("textarea");
  copy.setAttribute("readonly", "");
  // ok: shared-panel-text-controls
  const check = createElement("input", { type: "checkbox" });
  // ok: shared-panel-text-controls
  const pick = React.createElement("input", { type: "file" });
  // ok: shared-panel-text-controls
  const choice = React.createElement("input", { type: "radio" });
  // ok: shared-panel-text-controls
  const field = <TextField trim={true} value={value} onChange={onChange} />;
}
