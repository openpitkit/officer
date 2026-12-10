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

import { useState } from "react";

/** Keep the editing buffer until blur so a trailing space can become an
 * internal space on the next keystroke. A parent reset wins immediately. */
export function useTextDraft(
  value: string,
  trim: boolean,
  onValueChange?: (value: string) => void,
) {
  const [draft, setDraft] = useState<string | null>(null);
  const editing = trim && draft !== null && draft.trim() === value;
  if (draft !== null && !editing) setDraft(null);
  return {
    value: editing ? draft : value,
    change(next: string) {
      if (trim) setDraft(next);
      onValueChange?.(trim ? next.trim() : next);
    },
    finish() {
      setDraft(null);
    },
  };
}
