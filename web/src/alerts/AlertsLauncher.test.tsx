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

import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { SidebarProvider } from "@/components/SidebarContext";
import { Button } from "@/components/ui/button";
import type { AuthContextValue } from "@/framework";
import { renderWithApi } from "@/test/apiClient";

import { agentMessage } from "./AgentMessage";
import { AlertsLauncher } from "./AlertsLauncher";
import { parseAlertList } from "./api";
import {
  Detail as OrderReviewDetail,
  summary as orderReviewSummary,
} from "./OrderReviewAlert";
import { registerAlertRenderer, type ActionableAlert } from "./registry";
import { mixedTradingAccess } from "./TradingAccessAlert";

registerAlertRenderer("agent_message", agentMessage);
registerAlertRenderer("test-ui", {
  summary: (alert, t) => `${t("alerts:title")}: ${String(alert.payload)}`,
  Detail: ({ pending, resolve }) => (
    <>
      <Button disabled={pending} onClick={() => void resolve("fail", {})}>
        Fail decision
      </Button>
      <Button disabled={pending} onClick={() => void resolve("accept", {})}>
        Accept decision
      </Button>
    </>
  ),
});

registerAlertRenderer("order_awaiting_review", {
  summary: orderReviewSummary,
  Detail: OrderReviewDetail,
});
registerAlertRenderer("mixed_trading_access", mixedTradingAccess);

const initial: ActionableAlert = {
  id: "event",
  type: "test-ui",
  at: "2026-11-12T08:00:00Z",
  source: "system",
  payload: "<script>unsafe()</script>",
  read: false,
  actions: ["fail", "accept"],
  deliveries: [{ channel: "other", failed: true }],
};

function mount(fetcher: typeof fetch, auth?: Partial<AuthContextValue>) {
  return renderWithApi(
    <MemoryRouter>
      <SidebarProvider>
        <AlertsLauncher />
      </SidebarProvider>
    </MemoryRouter>,
    { fetch: fetcher, auth },
  );
}

let icon: HTMLLinkElement;

beforeEach(() => {
  icon = document.createElement("link");
  icon.rel = "icon";
  document.head.append(icon);
});

afterEach(() => {
  icon.remove();
});

describe("actionable alerts", () => {
  it("labels agent titles literally and displays the plain text separately", async () => {
    const title = "Order awaiting review: {{account}} $t(alerts:title)";
    const text = "https://example.test/ **message**";
    const alert = {
      ...initial,
      type: "agent_message",
      payload: { title, text },
      actions: ["acknowledge"],
      read: true,
    };
    mount(async () => Response.json({ alerts: [alert], total: 1, unread: 0 }));
    await userEvent.click(
      await screen.findByRole("button", { name: /Alerts.*Unresolved: 1/ }),
    );
    const heading = await screen.findByText(`AI agent: ${title}`);
    expect(screen.getByText("AI agent", { exact: true })).toBeVisible();
    await userEvent.click(heading);
    expect(await screen.findByText(text)).toHaveAttribute("dir", "auto");
    expect(screen.queryByRole("link", { name: text })).toBeNull();
    expect(screen.getByText(/Officer has not verified/)).toBeVisible();
  });
  it("expands without resolving, shares read mutations, retains a failed action, then resolves", async () => {
    let alert: ActionableAlert | null = { ...initial };
    const calls: string[] = [];
    const fetcher = vi.fn<typeof fetch>(async (url, options) => {
      const path = String(url);
      calls.push(`${options?.method ?? "GET"} ${path}`);
      if (path.endsWith("/read")) {
        if (alert)
          alert = { ...alert, read: JSON.parse(String(options?.body)).read };
        return Response.json({ read: alert?.read });
      }
      if (path.endsWith("/actions/fail"))
        return Response.json(
          { error: "internal", message: "internal" },
          { status: 500 },
        );
      if (path.endsWith("/actions/accept")) {
        alert = null;
        return Response.json({
          action: "accept",
          actor: "operator",
          result: {},
        });
      }
      return Response.json({
        alerts: alert ? [alert] : [],
        total: alert ? 1 : 0,
        unread: alert && !alert.read ? 1 : 0,
      });
    });
    mount(fetcher);
    const launcher = await screen.findByRole("button", {
      name: /Alerts.*Unresolved: 1/,
    });
    await userEvent.click(launcher);
    expect(calls.filter((x) => x.includes("/read"))).toHaveLength(0);
    const drawer = screen.getByRole("dialog");
    await userEvent.click(
      within(drawer).getByRole("button", { name: /<script>unsafe/ }),
    );
    await within(drawer).findByRole("button", { name: "Mark unread" });
    expect(document.querySelector("script")).toBeNull();
    expect(
      within(drawer).getByText(
        "Delivery failed: other. The alert remains available here.",
      ),
    ).toBeInTheDocument();
    expect(alert).not.toBeNull();
    await userEvent.click(
      within(drawer).getByRole("button", { name: "Mark unread" }),
    );
    await waitFor(() => expect(alert?.read).toBe(false));
    await within(drawer).findByRole("button", { name: "Mark read" });
    expect(
      within(drawer).getByRole("button", { name: /<script>unsafe/ }),
    ).toHaveAttribute("aria-expanded", "true");
    await userEvent.click(
      within(drawer).getByRole("button", { name: "Fail decision" }),
    );
    await within(drawer).findByRole("alert");
    expect(alert).not.toBeNull();
    expect(alert?.read).toBe(false);
    expect(
      calls.filter((x) => x.startsWith("PUT ") && x.endsWith("/read")),
    ).toHaveLength(2);
    await userEvent.click(
      within(drawer).getByRole("button", { name: "Accept decision" }),
    );
    await within(drawer).findByText("No unresolved alerts");
    expect(
      calls.some((x) =>
        x.includes("POST /app/api/v1/alerts/event/actions/accept"),
      ),
    ).toBe(true);
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(launcher).toHaveFocus());
    expect(
      screen.getByRole("button", { name: /Alerts.*Unresolved: 0/ }),
    ).toBeInTheDocument();
  });

  it("shows fetch errors and retries without fabricating zero counts", async () => {
    let failing = true;
    mount(
      vi.fn<typeof fetch>(async () =>
        failing
          ? Response.json({ error: "internal" }, { status: 500 })
          : Response.json({ alerts: [], total: 0, unread: 0 }),
      ),
    );
    const launcher = await screen.findByRole("button", {
      name: /Alerts.*Could not load alerts/,
    });
    await userEvent.click(launcher);
    const retry = await screen.findByRole("button", { name: "Retry" });
    failing = false;
    await userEvent.click(retry);
    await screen.findByText("No unresolved alerts");
  });

  it("refuses unsupported response shapes instead of silently dropping events", () => {
    expect(() => parseAlertList({ alerts: [], unread: 0, total: 1 })).toThrow(
      "Inconsistent",
    );
    expect(() =>
      parseAlertList({
        alerts: [{ ...initial, at: "unknown" }],
        unread: 1,
        total: 1,
      }),
    ).toThrow("Invalid alert");
    expect(() =>
      parseAlertList({ alerts: [], unread: -1, total: 0 }),
    ).toThrow();
  });
});

describe("alerts under split rights", () => {
  const REVIEW_SUMMARY = /^Order awaiting review: order\/1/;
  const ACCESS_SUMMARY = /^Paper and live access: Desk \(desk\)/;
  const reviewAlert: ActionableAlert = {
    id: "review",
    type: "order_awaiting_review",
    at: "2026-11-12T08:00:00Z",
    source: "panel",
    payload: { order: "order/1", account: "desk", markCode: "size" },
    read: false,
    actions: ["close"],
    deliveries: [],
  };
  const accessAlert: ActionableAlert = {
    id: "access",
    type: "mixed_trading_access",
    at: "2026-11-12T09:00:00Z",
    source: "panel",
    payload: { account: "desk", title: "Desk" },
    read: false,
    actions: ["acknowledge"],
    deliveries: [],
  };

  /** Serves both alerts and records every request as "METHOD path". */
  function serveAlerts() {
    const calls: string[] = [];
    const fetcher = vi.fn<typeof fetch>(async (url, options) => {
      const path = String(url);
      calls.push(`${options?.method ?? "GET"} ${path}`);
      if (path.endsWith("/read")) return Response.json({ read: true });
      return Response.json({
        alerts: [reviewAlert, accessAlert],
        total: 2,
        unread: 2,
      });
    });
    return { calls, fetcher };
  }

  /** Opens the drawer and expands the alert; returns its section, which holds
   *  the alert's own controls apart from the dialog's close icon. */
  async function expand(summary: RegExp, opened = false) {
    if (!opened) {
      await userEvent.click(
        await screen.findByRole("button", { name: /Alerts.*Unresolved: 2/ }),
      );
    }
    const drawer = screen.getByRole("dialog");
    const header = await within(drawer).findByRole("button", {
      name: summary,
    });
    await userEvent.click(header);
    await waitFor(() =>
      expect(header).toHaveAttribute("aria-expanded", "true"),
    );
    const section = header.closest("section");
    if (section === null) throw new Error("alert section not found");
    return section;
  }

  const wroteRead = (calls: string[]) =>
    calls.some((x) => x.startsWith("PUT ") && x.endsWith("/read"));

  it("is absent and sends no request while the list route is denied", async () => {
    const { calls, fetcher } = serveAlerts();
    const { container } = mount(fetcher, { can: (id) => id !== "alerts.list" });

    await new Promise((resolve) => setTimeout(resolve, 20));

    expect(container).toBeEmptyDOMElement();
    expect(calls).toEqual([]);
  });

  it("offers neither Close nor Acknowledge while resolving is denied", async () => {
    const { calls, fetcher } = serveAlerts();
    mount(fetcher, { can: (id) => id !== "alerts.action.post" });

    const review = await expand(REVIEW_SUMMARY);
    expect(
      within(review).getByRole("button", { name: "Open order" }),
    ).toBeInTheDocument();
    expect(
      within(review).queryByRole("button", { name: "Close" }),
    ).not.toBeInTheDocument();
    expect(
      within(review).getByRole("button", { name: /^Mark (un)?read$/ }),
    ).toBeInTheDocument();
    await waitFor(() => expect(wroteRead(calls)).toBe(true));

    const access = await expand(ACCESS_SUMMARY, true);
    expect(
      within(access).queryByRole("button", { name: "Acknowledge" }),
    ).not.toBeInTheDocument();
    expect(
      within(access).getByRole("button", { name: /^Mark (un)?read$/ }),
    ).toBeInTheDocument();
    expect(calls.some((x) => x.includes("/actions/"))).toBe(false);
  });

  it("offers Close and Acknowledge while resolving is allowed", async () => {
    const { fetcher } = serveAlerts();
    mount(fetcher);

    const review = await expand(REVIEW_SUMMARY);
    expect(
      within(review).getByRole("button", { name: "Close" }),
    ).toBeInTheDocument();
    const access = await expand(ACCESS_SUMMARY, true);
    expect(
      within(access).getByRole("button", { name: "Acknowledge" }),
    ).toBeInTheDocument();
  });

  it("expands without marking read while the read route is denied", async () => {
    const { calls, fetcher } = serveAlerts();
    mount(fetcher, { can: (id) => id !== "alerts.read.put" });

    const review = await expand(REVIEW_SUMMARY);

    expect(
      within(review).getByRole("button", { name: "Close" }),
    ).toBeInTheDocument();
    expect(
      within(review).queryByRole("button", { name: /^Mark (un)?read$/ }),
    ).not.toBeInTheDocument();
    expect(wroteRead(calls)).toBe(false);
  });
});
