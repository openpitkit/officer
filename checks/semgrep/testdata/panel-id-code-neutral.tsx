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

function accentCode(code) {
  // ruleid: panel-id-code-neutral
  return <IdCell value={code}><span className="nums text-accent">{code}</span></IdCell>;
}

function accentMarker(code) {
  // ruleid: panel-id-code-neutral
  return <IdCell value={code}><span className="text-accent" /></IdCell>;
}

function neutralCode(code) {
  // ok: panel-id-code-neutral
  return <IdCell value={code}><span className="nums text-muted-lt">{code}<i className="text-accent" /></span></IdCell>;
}

function orderAnchor(code) {
  // ok: panel-id-code-neutral
  return <IdCell value={code}><a className="text-accent" href="/orders">{code}</a></IdCell>;
}

function orderLink(code) {
  // ok: panel-id-code-neutral
  return <IdCell value={code}><Link className="text-accent" to="/orders">{code}</Link></IdCell>;
}

function codeButton(code) {
  // ok: panel-id-code-neutral
  return <IdCell value={code}><button className="text-accent" type="button" /></IdCell>;
}
