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

import type { ReactNode } from "react";

import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { PageFrame } from "@/components/PageFrame";
import { DisplaySwitches } from "@/components/DisplaySwitches";
import { DisplayPreferencesProvider } from "@/theme/DisplayPreferencesProvider";
import { SidebarContext } from "@/components/sidebar-context";

function renderFrame(ui: ReactNode, toggle = vi.fn()) {
  render(
    <SidebarContext.Provider
      value={{
        open: false,
        toggle,
        close: vi.fn(),
        collapsed: false,
        toggleCollapsed: vi.fn(),
      }}
    >
      {ui}
    </SidebarContext.Provider>,
  );
  return toggle;
}

describe("PageFrame", () => {
  it("measures each compact level in both directions and closes open menus on a level change", async () => {
    let resize: () => void = () => {
      throw new Error("Missing ResizeObserver");
    };
    vi.stubGlobal(
      "ResizeObserver",
      class {
        private readonly notify: () => void;
        constructor(notify: () => void) {
          this.notify = notify;
        }
        observe(element: Element) {
          if (element.tagName === "HEADER") resize = this.notify;
        }
        disconnect() {}
      },
    );
    try {
      renderFrame(
        <DisplayPreferencesProvider>
          <PageFrame title="Orders" controls={<DisplaySwitches />}>
            content
          </PageFrame>
        </DisplayPreferencesProvider>,
      );
      const header = screen.getByRole("banner");
      const controls = header.querySelector(".topbar-actions")!;
      let available = 400;
      Object.defineProperty(controls, "clientWidth", { get: () => available });
      Object.defineProperty(controls.firstElementChild, "scrollWidth", {
        get: () =>
          [400, 300, 200, 100][Number(header.dataset.topbarCompactLevel)],
      });
      for (const [width, level] of [
        [400, 0],
        [300, 1],
        [200, 2],
        [100, 3],
        [300, 1],
        [400, 0],
      ]) {
        available = width;
        await act(async () => {
          resize();
          await new Promise(requestAnimationFrame);
        });
        expect(header.dataset.topbarCompactLevel).toBe(String(level));
        expect(screen.queryByRole("menu")).not.toBeInTheDocument();
        if (level === 1) {
          await userEvent.click(
            screen.getByRole("button", { name: "Trading style" }),
          );
          expect(screen.getByRole("menu")).toBeVisible();
        }
      }
    } finally {
      vi.unstubAllGlobals();
    }
  });
  it("keeps an optional status on the existing menu affordance", () => {
    render(
      <SidebarContext.Provider
        value={{
          open: false,
          toggle: vi.fn(),
          close: vi.fn(),
          collapsed: false,
          toggleCollapsed: vi.fn(),
          indicator: <span>3 unread alerts</span>,
        }}
      >
        <PageFrame title="Orders">content</PageFrame>
      </SidebarContext.Provider>,
    );
    expect(
      within(
        screen.getByRole("button", { name: "Toggle navigation" }),
      ).getByText("3 unread alerts"),
    ).toBeInTheDocument();
  });
  it("shows the title and toggles the navigation from the menu button", async () => {
    const toggle = renderFrame(<PageFrame title="Orders">content</PageFrame>);

    const topBar = screen.getByRole("banner");
    expect(
      within(topBar).getByRole("heading", { level: 1, name: "Orders" }),
    ).toBeInTheDocument();

    await userEvent.click(
      within(topBar).getByRole("button", { name: "Toggle navigation" }),
    );
    expect(toggle).toHaveBeenCalledTimes(1);
  });

  it("places the controls in the top bar and the children in the content column", () => {
    renderFrame(
      <PageFrame
        title="Orders"
        controls={<button type="button">Refresh</button>}
      >
        <p>Order list</p>
      </PageFrame>,
    );

    const topBar = screen.getByRole("banner");
    const main = screen.getByRole("main");
    expect(
      within(topBar).getByRole("button", { name: "Refresh" }),
    ).toBeInTheDocument();
    expect(within(main).queryByRole("button", { name: "Refresh" })).toBeNull();
    expect(within(main).getByText("Order list")).toBeInTheDocument();
    expect(within(topBar).queryByText("Order list")).toBeNull();
  });

  it("caps the content column unless the page is wide", () => {
    renderFrame(<PageFrame title="Orders">capped</PageFrame>);
    renderFrame(
      <PageFrame title="Orders" wide>
        whole width
      </PageFrame>,
    );

    const cap = "max-w-[var(--content-max)]";
    expect(screen.getByText("capped")).toHaveClass("w-full", cap);
    expect(screen.getByText("whole width")).toHaveClass("w-full");
    expect(screen.getByText("whole width")).not.toHaveClass(cap);
  });

  it("renders no control area when no controls are given", () => {
    renderFrame(<PageFrame title="Orders">content</PageFrame>);

    const topBar = screen.getByRole("banner");
    expect(topBar.querySelector(".topbar-actions")).toBeNull();
    expect(within(topBar).getAllByRole("button")).toHaveLength(1);
  });

  it("caps the title width and keeps its group unshrunk beside controls", () => {
    renderFrame(
      <PageFrame
        title="Orders"
        controls={<button type="button">Refresh</button>}
      >
        content
      </PageFrame>,
    );

    const title = screen.getByRole("heading", { level: 1 });
    expect(title).toHaveClass("min-w-0", "truncate", "max-w-[40vw]");
    expect(title.parentElement).toHaveClass("min-w-0", "shrink-0");
  });

  it("lets the title take the whole bar and still truncate without controls", () => {
    renderFrame(<PageFrame title="Orders">content</PageFrame>);

    const title = screen.getByRole("heading", { level: 1 });
    expect(title).toHaveClass("min-w-0", "truncate");
    expect(title).not.toHaveClass("max-w-[40vw]");
    expect(title.parentElement).toHaveClass("min-w-0");
    expect(title.parentElement).not.toHaveClass("shrink-0");
    expect(
      screen.getByRole("button", { name: "Toggle navigation" }),
    ).toHaveClass("shrink-0");
    expect(title.previousElementSibling).toHaveClass("bg-accent", "shrink-0");
  });
});
