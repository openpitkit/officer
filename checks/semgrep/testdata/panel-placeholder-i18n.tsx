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

function sampleCode(code) {
  // ruleid: panel-placeholder-i18n
  return <Input value={code} placeholder="acc-1" onChange={setCode} />;
}

function sampleWithChildren(code) {
  // ruleid: panel-placeholder-i18n
  return <Field value={code} placeholder="USD"><Hint /></Field>;
}

function sampleInBraces(code) {
  // ruleid: panel-placeholder-i18n
  return <Input value={code} placeholder={"AAPL"} />;
}

function sampleInTernary(single) {
  // ruleid: panel-placeholder-i18n
  return <NumberStepper placeholder={single ? "Value" : t("filters.placeholders.min")} />;
}

function sampleInElse(single) {
  // ruleid: panel-placeholder-i18n
  return <NumberStepper placeholder={single ? t("filters.placeholders.value") : "Min"} />;
}

function sampleInSpec() {
  // ruleid: panel-placeholder-i18n
  return { key: "url", kind: "text", placeholder: "http://127.0.0.1:5000" };
}

function sampleInSpecTernary(paper) {
  // ruleid: panel-placeholder-i18n
  return { key: "port", placeholder: paper ? "4002" : "4001" };
}

function catalogPlaceholder(t, code) {
  // ok: panel-placeholder-i18n
  return <Input value={code} placeholder={t("accounts:createAccount.codeLabel")} />;
}

function catalogTernary(t, single) {
  // ok: panel-placeholder-i18n
  return <NumberStepper placeholder={single ? t("filters.placeholders.value") : t("filters.placeholders.min")} />;
}

function emptyPlaceholder(stored) {
  // ok: panel-placeholder-i18n
  return <SecretInput placeholder={stored ? t("settings.keepStoredSecret") : ""} />;
}

function placeholderKeyInSpec() {
  // ok: panel-placeholder-i18n
  return { key: "clientId", placeholderKey: "marketData:settings.autoClientId" };
}

function forwardedPlaceholder(placeholder) {
  // ok: panel-placeholder-i18n
  return <Input placeholder={placeholder} />;
}
