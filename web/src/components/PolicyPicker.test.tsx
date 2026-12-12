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
import { I18nextProvider } from "react-i18next";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { registerAppVocabulary } from "@/appDefaults";
import { PolicyPicker } from "@/components/PolicyPicker";
import type { Policy } from "@/api/vocabulary";
import i18n from "@/i18n";

beforeEach(async () => {
  await i18n.changeLanguage("en");
  registerAppVocabulary();
});

function renderPicker(allowed: (policy: Policy) => boolean = () => true) {
  const onSelect = vi.fn();
  render(
    <I18nextProvider i18n={i18n}>
      <PolicyPicker allowed={allowed} onSelect={onSelect} />
    </I18nextProvider>,
  );
  return onSelect;
}

describe("PolicyPicker", () => {
  it("opens a group and selects a policy immediately while article links remain independent", async () => {
    const user = userEvent.setup();
    const onSelect = renderPicker();
    expect(screen.getAllByRole("button")).toHaveLength(3);
    expect(screen.queryByRole("searchbox")).not.toBeInTheDocument();
    expect(screen.queryByRole("combobox")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /^Orders/ }));
    expect(
      screen.queryByRole("button", { name: /^Realized/ }),
    ).not.toBeInTheDocument();
    const button = screen.getByRole("button", { name: /^Order size limit/ });
    const tile = button.parentElement;
    if (!tile) throw new Error("Policy tile missing");
    const article = within(tile).getByRole("link", { name: "Details" });
    expect(article).toHaveAttribute(
      "href",
      "https://officer.openpit.dev/how-it-works/order-size-and-rate/?officer#extra-zero",
    );
    await user.click(article);
    expect(onSelect).not.toHaveBeenCalled();
    await user.click(button);
    expect(onSelect).toHaveBeenCalledExactlyOnceWith("order_size_limit");
  });

  it("shows an ordinary empty group and returns to all three groups", async () => {
    const user = userEvent.setup();
    const onSelect = renderPicker();
    await user.click(
      screen.getByRole("button", { name: /^Confirmation and review/ }),
    );
    expect(screen.getAllByRole("button")).toHaveLength(1);
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(
      screen.queryByText(/0\.4|planned|coming soon/i),
    ).not.toBeInTheDocument();
    expect(onSelect).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "All groups" }));
    expect(screen.getAllByRole("button")).toHaveLength(3);
  });

  it("ends a tile's link row with its policy guide, which does not select it", async () => {
    const user = userEvent.setup();
    const onSelect = renderPicker();
    await user.click(screen.getByRole("button", { name: /^Orders/ }));
    for (const [policy, name, id] of [
      [/^Order size limit/, "order size limit", "aXXWLLw3Jm0"],
      [/^Rate limit/, "order rate limit", "BpQoS5UUEsU"],
    ] as const) {
      const tile = screen.getByRole("button", { name: policy }).parentElement;
      if (!tile) throw new Error("Policy tile missing");
      const guide = within(tile).getByRole("link", {
        name: `Video guide on YouTube: ${name}`,
      });
      expect(guide).toHaveAttribute(
        "href",
        `https://www.youtube.com/watch?v=${id}`,
      );
      await user.click(guide);
    }
    expect(onSelect).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "All groups" }));
    await user.click(screen.getByRole("button", { name: /^P&L/ }));
    for (const [policy, name] of [
      [/^Realized profit and loss/, "stopping on P&L"],
      [/^Unrealized profit and loss/, "stopping on an unrealized loss"],
      [/^Total profit and loss/, "stopping on an unrealized loss"],
    ] as const) {
      const tile = screen.getByRole("button", { name: policy }).parentElement;
      if (!tile) throw new Error("Policy tile missing");
      expect(
        within(tile).getByRole("link", { name: /^Video guide on YouTube:/ }),
      ).toHaveAccessibleName(`Video guide on YouTube: ${name}`);
    }
  });

  it("groups all P&L policies and excludes the permanent funds mode", async () => {
    const user = userEvent.setup();
    renderPicker();
    expect(
      screen.queryByRole("button", { name: /^Funds/ }),
    ).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /^P&L/ }));
    expect(
      screen.getByRole("button", { name: /^Realized/ }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /^Unrealized/ }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Total/ })).toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: "Details" })).toHaveLength(3);
    expect(screen.queryByText("Funds limit mode")).not.toBeInTheDocument();
  });

  it("omits a denied policy and still offers the others of its group", async () => {
    const user = userEvent.setup();
    renderPicker((policy) => policy !== "rate_limit");
    await user.click(screen.getByRole("button", { name: /^Orders/ }));
    expect(
      screen.getByRole("button", { name: /^Order size limit/ }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /^Rate limit/ }),
    ).not.toBeInTheDocument();
  });

  it("does not render a group whose every policy is denied", async () => {
    const pnl = new Set([
      "spot_funds_pnl_bounds_kill_switch",
      "spot_funds_unrealized_pnl_bounds_kill_switch",
      "spot_funds_total_pnl_bounds_kill_switch",
    ]);
    renderPicker((policy) => !pnl.has(policy));
    expect(screen.getByRole("button", { name: /^Orders/ })).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /^P&L/ }),
    ).not.toBeInTheDocument();
  });
});
