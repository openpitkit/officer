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
  it("shows the current preferences, describes the styles, and restores focus after selection", async () => {
    const user = userEvent.setup();
    render(
      <DisplayPreferencesProvider
        densityStorageKey={densityStorageKey}
        tradeStyleStorageKey={tradeStyleStorageKey}
      >
        <DisplaySwitches />
      </DisplayPreferencesProvider>,
    );

    const trigger = screen.getByRole("button", {
      name: "Display: Compact, Tape",
    });
    expect(trigger).toHaveAttribute("title", "Display: Compact, Tape");
    expect(screen.getAllByRole("button")).toHaveLength(1);
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();

    await user.tab();
    expect(trigger).toHaveFocus();
    await user.keyboard("{Enter}");
    const density = within(screen.getByRole("group", { name: "Density" }));
    const style = within(screen.getByRole("group", { name: "Trading style" }));
    expect(density.getAllByRole("menuitemradio")).toHaveLength(3);
    expect(
      density.getByRole("menuitemradio", { name: "Roomy", checked: false }),
    ).toBeVisible();
    expect(
      density.getByRole("menuitemradio", { name: "Compact", checked: true }),
    ).toBeVisible();
    expect(style.getAllByRole("menuitemradio")).toHaveLength(2);
    const tape = style.getByRole("menuitemradio", {
      name: "Tape",
      checked: true,
    });
    const ladder = style.getByRole("menuitemradio", {
      name: "Ladder",
      checked: false,
    });
    expect(tape).toHaveAccessibleDescription(
      "For cash, spot, FX, and portfolio desks",
    );
    expect(ladder).toHaveAccessibleDescription(
      "For futures, options, and DOM desks",
    );

    await user.click(density.getByRole("menuitemradio", { name: "Dense" }));
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
    expect(trigger).toHaveAccessibleName("Display: Dense, Tape");
    expect(localStorage.getItem(densityStorageKey)).toBe("terminal");
    expect(document.documentElement).toHaveAttribute(
      "data-density",
      "terminal",
    );
    expect(document.documentElement).toHaveAttribute(
      "data-trade-style",
      "tape",
    );

    await user.keyboard("{Enter}{End}");
    expect(screen.getByRole("menuitemradio", { name: "Ladder" })).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
    expect(trigger).toHaveAccessibleName("Display: Dense, Ladder");
    expect(trigger).toHaveAttribute("title", "Display: Dense, Ladder");
    expect(localStorage.getItem(tradeStyleStorageKey)).toBe("ladder");
    expect(document.documentElement).toHaveAttribute(
      "data-trade-style",
      "ladder",
    );
    expect(document.documentElement).toHaveAttribute(
      "data-density",
      "terminal",
    );

    await user.click(trigger);
    expect(
      screen.getByRole("menuitemradio", { name: "Dense", checked: true }),
    ).toBeVisible();
    expect(
      screen.getByRole("menuitemradio", { name: "Ladder", checked: true }),
    ).toBeVisible();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
    expect(trigger).toHaveAccessibleName("Display: Dense, Ladder");
  });
});
