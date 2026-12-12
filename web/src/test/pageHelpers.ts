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

import { fireEvent, screen, within } from "@testing-library/react";
import type userEvent from "@testing-library/user-event";
import { expect, vi } from "vitest";

/** A refused link leaves every segment off until the operator chooses one. */
export async function confirmRefusedSegment(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
  choice: string,
) {
  const issue = /Unknown filter in this link|appears more than once/;
  expect(screen.getByText(issue)).toBeVisible();
  const group = within(screen.getByRole("group", { name }));
  expect(group.queryAllByRole("button", { pressed: true })).toHaveLength(0);
  const button = group.getByRole("button", { name: choice });
  await user.click(button);
  expect(screen.queryByText(issue)).toBeNull();
  expect(button).toHaveAttribute("aria-pressed", "true");
}

/** Pick an option in a dialog without recursing through Radix focus scopes. */
export async function chooseDialogOption(
  user: ReturnType<typeof userEvent.setup>,
  trigger: HTMLElement,
  name: string | RegExp,
  inspect?: (options: HTMLElement[], selected: HTMLElement) => void,
) {
  const focus = vi
    .spyOn(HTMLElement.prototype, "focus")
    .mockImplementation(() => {});
  try {
    await user.click(trigger);
    const option = await screen.findByRole("option", { name });
    inspect?.(screen.getAllByRole("option"), option);
    await user.click(option);
  } finally {
    focus.mockRestore();
  }
}

/**
 * Query of a page's share link. A link is read from its href; a share button
 * is clicked with a modifier and the URL it hands to window.open is read.
 */
export function shareLinkParams(share: HTMLElement): URLSearchParams {
  return shareLinkUrl(share).searchParams;
}

export function shareLinkUrl(share: HTMLElement): URL {
  let href = share.getAttribute("href");
  if (href === null) {
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    fireEvent.click(share, { ctrlKey: true });
    const opened = open.mock.calls[0]?.[0];
    open.mockRestore();
    if (typeof opened !== "string") {
      throw new Error("share link did not open");
    }
    href = opened;
  }
  return new URL(href, window.location.origin);
}

/** Reopen the panel's own URL with a fresh reader, including the route. */
export function reopenFilterLink(
  renderPage: (path: string) => { unmount: () => void },
  path: string,
  role: "button" | "link" = "button",
) {
  const page = renderPage(path);
  const url = shareLinkUrl(filterSetShare(role));
  page.unmount();
  const expected = new URL(path, window.location.origin);
  expect(url.pathname).toBe(expected.pathname);
  const reopened = renderPage(url.pathname + url.search);
  expect(
    screen.queryByText(/Unknown filter in this link|appears more than once/),
  ).toBeNull();
  expect(filterSetShare(role)).toBeVisible();
  expect([...url.searchParams]).toEqual(
    expect.arrayContaining([...expected.searchParams]),
  );
  reopened.unmount();
}

/** The share control of the current filter set, a button or a link. */
export function filterSetShare(role: "button" | "link"): HTMLElement {
  return screen.getByRole(role, {
    name: /copy a link to the current filter set/i,
  });
}

/** Column count of the loading TableSkeleton currently on screen. */
export function skeletonColumns(): number {
  const bar = screen.getByRole("status", { busy: true }).querySelector(".h-3");
  if (!bar?.parentElement) {
    throw new Error("loading skeleton row not found");
  }
  return bar.parentElement.children.length;
}

/** Store the operator's choice of the digits tables show, as the panel does. */
export function storeDecimals(
  places: "all" | number,
  zeros: "shown" | "hidden" = "shown",
) {
  localStorage.setItem("pit-officer-decimal-places", String(places));
  localStorage.setItem("pit-officer-trailing-zeros", zeros);
}
