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
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";

import { DurationPicker } from "@/components/DurationPicker";
import {
  durationToWindowMs,
  windowMsToDuration,
} from "@/framework/api/windowDuration";
import "@/i18n";

it.each([
  [1, "1ms"],
  [500, "500ms"],
  [1001, "1001ms"],
  [1500, "1500ms"],
  [90000000, "25h"],
  [9223372036854, "9223372036854ms"],
] as const)("round-trips %i milliseconds exactly", (ms, duration) => {
  expect(windowMsToDuration(ms)).toBe(duration);
  expect(durationToWindowMs(duration)).toBe(ms);
});

it.each([
  ["1.001s", 1001],
  ["0.00005m", 3],
  ["1.0001s", null],
  ["9223372036855ms", null],
  ["0ms", null],
] as const)("converts %s without rounding or truncating", (duration, ms) => {
  expect(durationToWindowMs(duration)).toBe(ms);
});

it("disables the unit selector when the picker is disabled", () => {
  render(
    <DurationPicker
      id="duration"
      value="5m"
      disabled
      onChange={vi.fn()}
      validate={() => null}
    />,
  );
  expect(screen.getByRole("combobox")).toHaveAttribute("data-disabled");
});

it("keeps the unit on local clear and syncs external changes", async () => {
  function Controlled() {
    const [value, setValue] = useState("5m");
    return (
      <>
        <DurationPicker
          id="duration"
          value={value}
          disabled={false}
          onChange={setValue}
          validate={() => null}
        />
        <output>{value}</output>
        <button type="button" onClick={() => setValue("2h")}>
          replace
        </button>
        <button type="button" onClick={() => setValue("")}>
          reset
        </button>
      </>
    );
  }

  const user = userEvent.setup();
  render(<Controlled />);
  const amount = screen.getByRole("textbox");
  const unit = screen.getByRole("combobox");

  await user.clear(amount);
  expect(screen.getByRole("status")).toBeEmptyDOMElement();
  expect(amount).toHaveValue("");
  expect(unit).toHaveTextContent("minutes");

  await user.click(screen.getByRole("button", { name: "replace" }));
  expect(amount).toHaveValue("2");
  expect(unit).toHaveTextContent("hours");

  await user.click(screen.getByRole("button", { name: "reset" }));
  expect(amount).toHaveValue("");
  expect(unit).toHaveTextContent(/^seconds$/);
});

it("edits the selected unit and displays the caller's validation", async () => {
  const user = userEvent.setup();
  const onChange = vi.fn();
  render(
    <DurationPicker
      id="duration"
      value="25h"
      disabled={false}
      onChange={onChange}
      validate={(value) =>
        value === "25h" ? "duration.mustNotExceed24h" : null
      }
    />,
  );
  expect(screen.getByRole("textbox")).toHaveValue("25");
  expect(screen.getByRole("combobox")).toHaveTextContent("hours");
  expect(screen.getByText("Must not exceed 24 hours.")).toBeVisible();
  await user.click(screen.getByRole("combobox"));
  await user.click(screen.getByRole("option", { name: "milliseconds" }));
  expect(onChange).toHaveBeenLastCalledWith("25ms");
  expect(screen.queryByText("Must not exceed 24 hours.")).toBeNull();
});
