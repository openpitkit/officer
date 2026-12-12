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

import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { SplitTime } from "@/components/SplitTime";
import { formatDate, formatTime } from "@/i18n/format";

describe("SplitTime", () => {
  it("keeps the date and the time unbreakable on their own", () => {
    const iso = "2026-06-24T16:41:52Z";
    render(<SplitTime iso={iso} />);

    for (const part of [formatDate(iso), formatTime(iso)]) {
      expect(screen.getByText(part)).toHaveClass("whitespace-nowrap");
    }
  });

  it("shows a dash for no time and an unreadable time as it came", () => {
    render(
      <>
        <SplitTime iso="" />
        <SplitTime iso="not a time" />
      </>,
    );

    expect(screen.getByText("-")).toBeVisible();
    expect(screen.getByText("not a time")).toBeVisible();
  });
});
