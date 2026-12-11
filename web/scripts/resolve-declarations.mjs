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

import { readdir, readFile, writeFile } from "node:fs/promises";
import { dirname, join, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";

// The declaration tree mirrors src. TypeScript resolves paths but preserves
// the original specifier, which is meaningless outside this package.
const lib = fileURLToPath(new URL("../lib/", import.meta.url));
for (const name of await readdir(lib, { recursive: true })) {
  if (!name.endsWith(".d.ts")) continue;
  const path = join(lib, name);
  const original = await readFile(path, "utf8");
  let text = original;
  const { importedFiles } = ts.preProcessFile(original);
  for (const { fileName, pos, end } of importedFiles.reverse()) {
    if (!fileName.startsWith("@/")) continue;
    const target = join(lib, fileName.slice(2));
    const specifier = relative(dirname(path), target).split(sep).join("/");
    const prefix = specifier.startsWith("../") ? "" : "./";
    // The scanner reports the opening quote as the start of the reference.
    if (original.slice(pos + 1, end + 1) !== fileName) {
      throw new Error(`Unexpected module reference in ${name} at ${pos}`);
    }
    text = text.slice(0, pos + 1) + prefix + specifier + text.slice(end + 1);
  }
  if (/["']@\//.test(text))
    throw new Error(`Unresolved source alias in ${name}`);
  if (text !== original) await writeFile(path, text);
}
