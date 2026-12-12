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

import { act, fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";

import { DuplicateOrderGuard } from "@/components/DuplicateOrderGuard";
import { jsonResponse, renderWithApi } from "@/test/apiClient";
import { deferred } from "@/test/deferred";

const off = { enabled: false };
const active = { enabled: true, threshold: 3, windowMs: 1500 };
const invalid = { ...active, threshold: 1 };

const button = (name: string) => screen.getByRole("button", { name });
const threshold = () => screen.getByLabelText("Reject from attempt");
const duration = () => screen.getByLabelText("Window");
const summary =
  "Reject from attempt 3 while the number of earlier matches in the last 1500ms is at least 2.";

it("ends its title row with the duplicate orders guide, in the form too", async () => {
  const user = userEvent.setup();
  renderWithApi(<DuplicateOrderGuard />, {
    fetch: async () => jsonResponse(off),
  });
  const guide = () =>
    screen.getByRole("link", {
      name: "Video guide on YouTube: duplicate orders",
    });
  const set = await screen.findByRole("button", { name: "Set limit" });
  expect(guide().previousElementSibling).toBe(set);
  await user.click(set);
  expect(threshold()).toBeVisible();
  expect(screen.getByRole("heading").parentElement).toContainElement(guide());
});

it("saves a whole millisecond window and turns off with no extra fields", async () => {
  let limit: unknown = off;
  const requests: unknown[] = [];
  const user = userEvent.setup();
  renderWithApi(<DuplicateOrderGuard />, {
    fetch: async (url, init) => {
      if (String(url) !== "/app/api/v1/limits/duplicate-orders")
        throw new Error(String(url));
      if (init?.method === "PUT") {
        limit = JSON.parse(String(init.body));
        requests.push(limit);
      }
      return jsonResponse(limit);
    },
  });
  await user.click(await screen.findByRole("button", { name: "Set limit" }));
  expect(button("Save")).toBeDisabled();
  await user.type(threshold(), "1");
  await user.type(duration(), "1.5");
  expect(button("Save")).toBeDisabled();
  await user.clear(threshold());
  await user.type(threshold(), "3");
  await user.click(button("Save"));
  expect(await screen.findByText(summary)).toBeVisible();
  expect(requests).toEqual([active]);
  await user.click(button("Edit"));
  await user.click(button("Turn off"));
  expect(
    await screen.findByText(/Identical orders are not limited/),
  ).toBeVisible();
  expect(requests.at(-1)).toEqual(off);
});

it.each([
  {
    field: threshold,
    text: "1e3",
    message: "Enter a whole number, such as 10: digits only.",
    corrected: "1000",
    sent: { ...active, threshold: 1000 },
  },
  {
    field: threshold,
    text: " 4",
    message: "Enter a whole number, such as 10: digits only.",
    corrected: "4",
    sent: { ...active, threshold: 4 },
  },
  {
    field: duration,
    text: "1,5",
    message:
      "Enter a number such as 1234.5: a point for decimals, no commas or spaces.",
    corrected: "1600",
    sent: { ...active, windowMs: 1600 },
  },
  {
    field: duration,
    text: "0",
    message: "Invalid duration.",
    corrected: "1600",
    sent: { ...active, windowMs: 1600 },
  },
])(
  "keeps $text as typed and saves nothing until it is corrected",
  async ({ field, text, message, corrected, sent }) => {
    const user = userEvent.setup();
    const fetch = vi.fn<typeof globalThis.fetch>(async () =>
      jsonResponse(active),
    );
    renderWithApi(<DuplicateOrderGuard />, { fetch });
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.clear(field());
    await user.paste(text);
    expect(field()).toHaveValue(text);
    expect(field()).toHaveAccessibleDescription(message);
    expect(screen.getAllByText(message)).toHaveLength(1);
    expect(button("Save")).toBeDisabled();
    fireEvent.submit(button("Save").closest("form")!);
    await user.clear(field());
    await user.type(field(), corrected);
    expect(screen.queryByText(message)).toBeNull();
    await user.click(button("Save"));
    const puts = fetch.mock.calls.filter(([, init]) => init?.method === "PUT");
    expect(puts.map(([, init]) => JSON.parse(String(init?.body)))).toEqual([
      sent,
    ]);
  },
);

it.each([
  { amount: "1m", unit: "seconds" },
  { amount: "1h30", unit: "minutes" },
])(
  "does not join the amount $amount and $unit into another window",
  async ({ amount, unit }) => {
    const message =
      "Enter a number such as 1234.5: a point for decimals, no commas or spaces.";
    const user = userEvent.setup();
    const fetch = vi.fn<typeof globalThis.fetch>(async () =>
      jsonResponse(active),
    );
    renderWithApi(<DuplicateOrderGuard />, { fetch });
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.click(screen.getByRole("combobox"));
    await user.click(screen.getByRole("option", { name: unit }));
    await user.clear(duration());
    await user.type(duration(), amount);
    expect(duration()).toHaveValue(amount);
    expect(duration()).toHaveAccessibleDescription(message);
    expect(screen.getAllByText(message)).toHaveLength(1);
    expect(button("Save")).toBeDisabled();
    fireEvent.submit(button("Save").closest("form")!);
    expect(fetch.mock.calls.some(([, init]) => init?.method === "PUT")).toBe(
      false,
    );
    await user.clear(duration());
    await user.type(duration(), "2");
    await user.click(button("Save"));
    const put = fetch.mock.calls.find(([, init]) => init?.method === "PUT");
    expect(JSON.parse(String(put?.[1]?.body))).toEqual({
      ...active,
      windowMs: unit === "seconds" ? 2000 : 120000,
    });
  },
);

it("keeps minutes when replacing a saved window amount", async () => {
  const user = userEvent.setup();
  const saved = { ...active, windowMs: 300000 };
  const fetch = vi.fn<typeof globalThis.fetch>(async () => jsonResponse(saved));
  renderWithApi(<DuplicateOrderGuard />, { fetch });
  await user.click(await screen.findByRole("button", { name: "Edit" }));
  await user.clear(duration());
  await user.type(duration(), "6");
  await user.click(button("Save"));
  const put = fetch.mock.calls.find(([, init]) => init?.method === "PUT");
  expect(JSON.parse(String(put?.[1]?.body))).toEqual({
    ...active,
    windowMs: 360000,
  });
});

it("clamps the threshold arrows at two", async () => {
  renderWithApi(<DuplicateOrderGuard />, {
    fetch: async () => jsonResponse(active),
  });
  fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
  fireEvent.keyDown(threshold(), { key: "ArrowDown" });
  fireEvent.keyDown(threshold(), { key: "ArrowDown" });
  expect(threshold()).toHaveValue("2");
});

it.each([invalid, { enabled: true }, { enabled: false, threshold: null }])(
  "does not show an invalid GET as off: %o",
  async (body) => {
    renderWithApi(<DuplicateOrderGuard />, {
      fetch: async () => jsonResponse(body),
    });
    expect(
      await screen.findByText("Could not read the duplicate order limit"),
    ).toBeVisible();
    expect(screen.queryByText(/Identical orders are not limited/)).toBeNull();
  },
);

it("keeps the editor after an invalid PUT response", async () => {
  renderWithApi(<DuplicateOrderGuard />, {
    fetch: async (_, init) =>
      jsonResponse(init?.method === "PUT" ? invalid : active),
  });
  fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
  fireEvent.click(button("Save"));
  expect(
    await screen.findByText(/must be an explicit limit or disabled/),
  ).toBeVisible();
  expect(threshold()).toHaveValue("3");
});

it("locks both window controls while saving a window longer than a day", async () => {
  const put = deferred<Response>();
  const fetch = vi.fn<typeof globalThis.fetch>(async (_, init) =>
    init?.method === "PUT" ? put.promise : jsonResponse(active),
  );
  renderWithApi(<DuplicateOrderGuard />, { fetch });
  fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
  fireEvent.change(duration(), { target: { value: "90000000" } });
  expect(button("Save")).toBeEnabled();
  fireEvent.click(button("Save"));
  expect(duration()).toBeDisabled();
  expect(screen.getByRole("combobox")).toBeDisabled();
  await act(async () => put.resolve(jsonResponse(active)));
  expect(JSON.parse(String(fetch.mock.calls[1][1]?.body))).toEqual({
    ...active,
    windowMs: 90000000,
  });
});

it("publishes the PUT response and ignores a late GET until a fresh GET succeeds", async () => {
  const late = deferred<Response>();
  const fresh = deferred<Response>();
  const put = deferred<Response>();
  const reads = [
    Promise.resolve(jsonResponse(off)),
    late.promise,
    fresh.promise,
  ];
  const fetch = vi.fn<typeof globalThis.fetch>(async (_, init) => {
    if (init?.method === "PUT") return put.promise;
    const next = reads.shift();
    if (!next) throw new Error("unexpected GET");
    return next;
  });
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  try {
    renderWithApi(<DuplicateOrderGuard />, { fetch });
    fireEvent.click(await screen.findByRole("button", { name: "Set limit" }));
    fireEvent.change(threshold(), { target: { value: "2" } });
    fireEvent.change(duration(), { target: { value: "90000" } });
    expect(button("Save")).toBeEnabled();
    await act(() => vi.advanceTimersByTimeAsync(5000));
    expect(fetch).toHaveBeenCalledTimes(2);
    fireEvent.click(button("Save"));
    await act(async () => put.resolve(jsonResponse(active)));
    expect(screen.getByText(/Reject from attempt 3/)).toBeVisible();
    expect(fetch.mock.calls[1][1]?.signal?.aborted).toBe(true);
    expect(fetch).toHaveBeenCalledTimes(4);
    await act(async () => late.resolve(jsonResponse(off)));
    fireEvent.click(button("Edit"));
    expect(threshold()).toHaveValue("3");
    expect(duration()).toHaveValue("1500");
    expect(screen.getByRole("combobox")).toHaveTextContent("milliseconds");
    fireEvent.change(threshold(), { target: { value: "5" } });
    await act(async () => fresh.resolve(jsonResponse(off)));
    expect(screen.getByText(/Identical orders are not limited/)).toBeVisible();
    expect(threshold()).toHaveValue("5");
  } finally {
    vi.useRealTimers();
  }
});

it("shows a successful PUT after an earlier manual retry fails", async () => {
  const retry = deferred<Response>();
  const put = deferred<Response>();
  const refresh = deferred<Response>();
  const reads = [
    Promise.resolve(jsonResponse(active)),
    Promise.resolve(jsonResponse(invalid)),
    retry.promise,
    refresh.promise,
    Promise.resolve(jsonResponse(invalid)),
  ];
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  try {
    renderWithApi(<DuplicateOrderGuard />, {
      fetch: async (_, init) => {
        if (init?.method === "PUT") return put.promise;
        const next = reads.shift();
        if (!next) throw new Error("unexpected GET");
        return next;
      },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    await act(() => vi.advanceTimersByTimeAsync(5000));
    fireEvent.click(button("Retry"));
    fireEvent.click(button("Turn off"));
    await act(async () => retry.reject(new Error("retry failed")));
    const error = "Could not read the duplicate order limit";
    expect(screen.getByText(error)).toBeVisible();
    await act(async () => put.resolve(jsonResponse(off)));
    expect(screen.getByText(/Identical orders are not limited/)).toBeVisible();
    expect(screen.queryByText(error)).toBeNull();
    expect(screen.queryByRole("status")).toBeNull();

    await act(async () => refresh.reject(new Error("refresh failed")));
    expect(screen.getByRole("status")).toHaveTextContent("refresh failed");
    fireEvent.click(button("Retry"));
    expect(await screen.findByText(error)).toBeVisible();
  } finally {
    vi.useRealTimers();
  }
});

it("marks the applied limit stale when its background refresh fails", async () => {
  const refresh = deferred<Response>();
  let applied = false;
  renderWithApi(<DuplicateOrderGuard />, {
    fetch: async (_, init) => {
      if (init?.method === "PUT") {
        applied = true;
        return jsonResponse(off);
      }
      return applied ? refresh.promise : jsonResponse(active);
    },
  });
  fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
  fireEvent.click(button("Turn off"));
  expect(
    await screen.findByText(/Identical orders are not limited/),
  ).toBeVisible();
  await act(async () => refresh.reject(new Error("refresh failed")));
  expect(screen.getByRole("status")).toBeVisible();
  expect(screen.getByText(/Identical orders are not limited/)).toBeVisible();
  expect(button("Set limit")).toBeEnabled();
  expect(screen.queryByRole("alert")).toBeNull();
});
