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

import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { I18nextProvider } from "react-i18next";
import { beforeEach, describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";
import {
  CsvTransferMenu,
  DecimalsMenu,
  PageSizeSelect,
  TablePagination,
} from "@/components/TableControls";
import { renderWithApi } from "@/test/apiClient";
import { storeDecimals } from "@/test/pageHelpers";
import { DisplayPreferencesProvider } from "@/theme/DisplayPreferencesProvider";
import { useDisplayPreferences } from "@/theme/display-context";

function renderWithI18n(node: ReactNode) {
  return render(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>);
}

describe("TablePagination", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
  });

  it("shows exact page controls only when total pages are known", () => {
    renderWithI18n(
      <TablePagination
        page={0}
        canPrevious={false}
        canNext={true}
        knownTotalPages={3}
        onPrevious={vi.fn()}
        onNext={vi.fn()}
        onPage={vi.fn()}
      />,
    );

    expect(screen.getByText("Page 1 of 3")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Go to page 2" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Last page" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("textbox", { name: "Go to page" }),
    ).toBeInTheDocument();
  });

  it("rejects whole non-digit page edits and preserves bounds", () => {
    const onPage = vi.fn();
    renderWithI18n(
      <TablePagination
        page={0}
        canPrevious={false}
        canNext
        knownTotalPages={3}
        onPrevious={vi.fn()}
        onNext={vi.fn()}
        onPage={onPage}
      />,
    );
    const input = screen.getByRole("textbox", { name: "Go to page" });
    fireEvent.change(input, { target: { value: "2" } });
    for (const value of ["-1", "1.5", "1,5", "1e2", "１２"]) {
      fireEvent.change(input, { target: { value } });
      expect(input).toHaveValue("2");
    }
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onPage).toHaveBeenLastCalledWith(1);
    expect(input).toHaveValue("");
    fireEvent.change(input, { target: { value: "99" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onPage).toHaveBeenLastCalledWith(2);
  });

  it("does not invent page counts for limited server lists", () => {
    renderWithI18n(
      <TablePagination
        page={0}
        canPrevious={false}
        canNext={true}
        onPrevious={vi.fn()}
        onNext={vi.fn()}
        onPage={vi.fn()}
      />,
    );

    expect(screen.getByText("Page 1")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Go to page 2" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Last page" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("textbox", { name: "Go to page" }),
    ).not.toBeInTheDocument();
  });

  it("keeps thousands of pages compact", () => {
    renderWithI18n(
      <TablePagination
        page={2499}
        canPrevious={true}
        canNext={true}
        knownTotalPages={5000}
        onPrevious={vi.fn()}
        onNext={vi.fn()}
        onPage={vi.fn()}
      />,
    );

    expect(screen.getByText("Page 2500 of 5000")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Go to page 1" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Go to page 2500" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Go to page 5000" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Go to page 42" }),
    ).not.toBeInTheDocument();
  });
});

describe("PageSizeSelect", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
  });

  it("renders a compact numeric trigger", () => {
    renderWithI18n(
      <PageSizeSelect
        value={50}
        onChange={vi.fn()}
        ariaLabel="Rows per page"
        rowCountLabel={(count) => `${count} rows per page`}
      />,
    );

    const trigger = screen.getByRole("combobox", { name: "Rows per page" });
    expect(trigger).toHaveTextContent("50");
    expect(trigger).not.toHaveTextContent("rows per page");
    expect(trigger).toHaveClass("w-16");
  });
});

describe("DecimalsMenu", () => {
  function Chosen() {
    return <output>{JSON.stringify(useDisplayPreferences().decimals)}</output>;
  }
  function renderMenu() {
    return renderWithI18n(
      <DisplayPreferencesProvider>
        <DecimalsMenu />
        <Chosen />
      </DisplayPreferencesProvider>,
    );
  }
  function chosen() {
    return JSON.parse(screen.getByRole("status", { hidden: true }).innerHTML);
  }

  beforeEach(async () => {
    await i18n.changeLanguage("en");
  });

  it("shows every digit until the operator chooses", async () => {
    renderMenu();
    expect(chosen()).toEqual({ places: null, hideZeros: false });
    const trigger = screen.getByRole("button", { name: "Decimals: all" });
    expect(trigger).not.toHaveClass("text-accent");

    await userEvent.setup().click(trigger);
    const places = screen.getAllByRole("menuitemradio");
    expect(places.map((item) => item.textContent)).toEqual([
      "All",
      ...Array.from({ length: 29 }, (_, index) => String(index)),
    ]);
    expect(places[0]).toBeChecked();
    expect(
      screen.getByRole("group", { name: "Decimals in all tables" }),
    ).toHaveAccessibleDescription("Extra digits are cut, not rounded.");
    expect(
      screen.getByRole("menuitemcheckbox", { name: "Hide trailing zeros" }),
    ).not.toBeChecked();
  });

  it("sets both settings in one opening and remembers them", async () => {
    const user = userEvent.setup();
    const { unmount } = renderMenu();
    await user.click(screen.getByRole("button", { name: "Decimals: all" }));
    await user.click(screen.getByRole("menuitemradio", { name: "4" }));
    await user.click(
      screen.getByRole("menuitemcheckbox", { name: "Hide trailing zeros" }),
    );
    expect(screen.getByRole("menuitemradio", { name: "4" })).toBeChecked();
    expect(chosen()).toEqual({ places: 4, hideZeros: true });
    unmount();

    renderMenu();
    expect(chosen()).toEqual({ places: 4, hideZeros: true });
    const trigger = screen.getByRole("button", {
      name: "Decimals: 4, no zeros",
    });
    expect(trigger).toHaveClass("text-accent");

    await user.click(trigger);
    await user.click(screen.getByRole("menuitemradio", { name: "All" }));
    expect(trigger).toHaveTextContent("Decimals: all, no zeros");
    await user.click(
      screen.getByRole("menuitemcheckbox", { name: "Hide trailing zeros" }),
    );
    expect(chosen()).toEqual({ places: null, hideZeros: false });
  });

  it.each(["29", "-1", "1.5", "04", "", "many"])(
    "shows every digit when the stored count is %j",
    (stored) => {
      storeDecimals("all", "hidden");
      localStorage.setItem("pit-officer-decimal-places", stored);
      renderMenu();
      expect(chosen()).toEqual({ places: null, hideZeros: true });
    },
  );
});

describe("CsvTransferMenu", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
  });

  const exports = [{ entity: "accounts" as const, label: "Accounts CSV" }];

  it("offers the export menu when business-csv.export.post is allowed", () => {
    renderWithApi(<CsvTransferMenu exports={exports} />);

    expect(
      screen.getByRole("button", { name: "Export CSV" }),
    ).toBeInTheDocument();
  });

  it("renders no menu when business-csv.export.post is denied", () => {
    renderWithApi(<CsvTransferMenu exports={exports} />, {
      auth: { can: (id) => id !== "business-csv.export.post" },
    });

    expect(screen.queryByRole("button", { name: "Export CSV" })).toBeNull();
  });
});
