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

import { Table, TableBody, TableCell, TableRow } from "@/components/ui/table";

describe("TableRow", () => {
  it("uses the same danger wash at rest and on hover and merges className", () => {
    render(
      <Table>
        <TableBody>
          <TableRow tone="danger" className="cursor-pointer">
            <TableCell>Rejected</TableCell>
          </TableRow>
        </TableBody>
      </Table>,
    );

    const row = screen.getByRole("row", { name: "Rejected" });
    expect(row).toHaveClass(
      "bg-[var(--danger-wash)]",
      "hover:bg-[var(--danger-wash)]",
      "cursor-pointer",
    );
    expect(row).not.toHaveClass("hover:bg-accent-dim");
  });

  it("keeps the default hover without a tone", () => {
    render(
      <Table>
        <TableBody>
          <TableRow>
            <TableCell>Submitted</TableCell>
          </TableRow>
        </TableBody>
      </Table>,
    );

    const row = screen.getByRole("row", { name: "Submitted" });
    expect(row).toHaveClass("hover:bg-accent-dim");
    expect(row).not.toHaveClass("bg-[var(--danger-wash)]");
    expect(row).not.toHaveClass("hover:bg-[var(--danger-wash)]");
  });
});
