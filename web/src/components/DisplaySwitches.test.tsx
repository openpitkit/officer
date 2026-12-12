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

import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it } from "vitest";

import { DisplaySwitches } from "@/components/DisplaySwitches";
import { DisplayPreferencesProvider } from "@/theme/DisplayPreferencesProvider";

const densityStorageKey = "display-menu-test-density";
const tradeStyleStorageKey = "display-menu-test-trade-style";

afterEach(() => {
  localStorage.removeItem(densityStorageKey);
  localStorage.removeItem(tradeStyleStorageKey);
});

describe("DisplaySwitches", () => {
  it("shares the selected value between each group and its menu", async () => {
    const user = userEvent.setup();
    render(
      <DisplayPreferencesProvider
        densityStorageKey={densityStorageKey}
        tradeStyleStorageKey={tradeStyleStorageKey}
      >
        <DisplaySwitches />
      </DisplayPreferencesProvider>,
    );
    const density = within(screen.getByRole("group", { name: "Density" }));
    const style = within(screen.getByRole("group", { name: "Trading style" }));
    await user.click(
      density.getByRole("button", { name: "Roomy", pressed: false }),
    );
    expect(
      density.getByRole("button", { name: "Roomy", pressed: true }),
    ).toBeVisible();
    await user.click(style.getByRole("button", { name: "Ladder" }));

    const densityMenu = screen.getByRole("button", { name: "Density" });
    expect(densityMenu).toHaveAccessibleDescription("Roomy");
    await user.click(densityMenu);
    expect(screen.getAllByRole("menuitemradio")).toHaveLength(3);
    await user.click(
      screen.getByRole("menuitemradio", { name: "Dense", checked: false }),
    );
    expect(densityMenu).toHaveFocus();
    expect(densityMenu).toHaveAccessibleDescription("Dense");
    expect(localStorage.getItem(densityStorageKey)).toBe("terminal");

    const styleMenu = screen.getByRole("button", { name: "Trading style" });
    expect(styleMenu).toHaveAccessibleDescription("Ladder");
    await user.click(styleMenu);
    expect(screen.getAllByRole("menuitemradio")).toHaveLength(2);
    expect(
      screen.getByRole("menuitemradio", { name: "Ladder", checked: true }),
    ).toHaveAccessibleDescription("For futures, options, and DOM desks");
    const tape = screen.getByRole("menuitemradio", {
      name: "Tape",
      checked: false,
    });
    expect(tape).toHaveAccessibleDescription(
      "For cash, spot, FX, and portfolio desks",
    );
    await user.click(tape);
    expect(styleMenu).toHaveFocus();
    expect(localStorage.getItem(tradeStyleStorageKey)).toBe("tape");
    expect(
      style.getByRole("button", { name: "Tape", pressed: true }),
    ).toBeVisible();
  });
});
