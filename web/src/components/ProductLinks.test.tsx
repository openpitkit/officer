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

import { ProductLinks } from "@/components/ProductLinks";

describe("ProductLinks", () => {
  it("links only the product sites and guides, in order", () => {
    render(<ProductLinks />);

    expect(
      screen
        .getAllByRole("link")
        .map((link) => [link.textContent, link.getAttribute("href")]),
    ).toEqual([
      ["Pit Officer website", "https://officer.openpit.dev?officer"],
      [
        "Questions about letting AI trade",
        "https://officer.openpit.dev/questions/?officer",
      ],
      ["Video guides", "https://officer.openpit.dev/video-guides/?officer"],
      ["OpenPit website", "https://openpit.dev?officer"],
    ]);
  });

  it("adds only the blog and a GitHub star on About", () => {
    render(<ProductLinks variant="about" />);

    expect(
      screen
        .getAllByRole("link")
        .map((link) => [link.textContent, link.getAttribute("href")]),
    ).toEqual([
      ["Pit Officer website", "https://officer.openpit.dev?officer"],
      ["Blog", "https://pitofficer.com/blog/?officer"],
      [
        "Questions about letting AI trade",
        "https://officer.openpit.dev/questions/?officer",
      ],
      ["Video guides", "https://officer.openpit.dev/video-guides/?officer"],
      ["OpenPit website", "https://openpit.dev?officer"],
      ["Star on GitHub", "https://github.com/openpitkit/officer"],
    ]);
  });
});
