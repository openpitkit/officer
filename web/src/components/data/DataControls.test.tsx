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

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { MemoryRouter, useLocation, useSearchParams } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  ActionButton,
  CloneButton,
  CopyIdButton,
  DeleteButton,
  FilterBar,
  FilterChip,
  FilterByButton,
  AutocompleteFilterField,
  OnlineFilterField,
  OPERATORS,
  NumberRangeFilter,
  Segmented,
  ShareLinkButton,
  SortableHeader,
  TextFilter,
  TimeRangeFilter,
  TradingButton,
  VenueAccessButton,
  type SortDirection,
} from "@/components/data";

describe("Segmented", () => {
  const options = [
    { value: "buy", label: "Buy" },
    { value: "sell", label: "Sell" },
  ];

  it("disables an individual option", async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();

    render(
      <Segmented
        options={[options[0], { ...options[1], disabled: true }]}
        onChange={onChange}
      />,
    );

    expect(screen.getByRole("button", { name: "Sell" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Buy" })).toBeEnabled();
    await user.click(screen.getByRole("button", { name: "Sell" }));
    expect(onChange).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Buy" }));
    expect(onChange).toHaveBeenCalledWith("buy");
  });

  it("disables every option when the control is disabled", async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();

    render(<Segmented options={options} disabled onChange={onChange} />);

    for (const button of screen.getAllByRole("button")) {
      expect(button).toBeDisabled();
      await user.click(button);
    }
    expect(onChange).not.toHaveBeenCalled();
  });

  it("provides a named group when ariaLabel is set", () => {
    render(<Segmented options={options} ariaLabel="Side" />);

    expect(screen.getByRole("group", { name: "Side" })).toBeInTheDocument();
  });

  it("does not add a group role without ariaLabel", () => {
    render(<Segmented options={options} />);

    expect(screen.queryByRole("group")).not.toBeInTheDocument();
  });

  it("leaves every option unpressed when the value matches none", () => {
    render(<Segmented options={options} value="" />);

    for (const button of screen.getAllByRole("button")) {
      expect(button).toHaveAttribute("aria-pressed", "false");
    }
  });
});

function UrlFilterHarness() {
  const [params, setParams] = useSearchParams();
  const account = params.get("account") ?? "";
  const group = params.get("group") ?? "";
  const location = useLocation();

  function update(name: string, value: string) {
    const next = new URLSearchParams(params);
    if (value.trim().length === 0) {
      next.delete(name);
    } else {
      next.set(name, value);
    }
    setParams(next, { replace: true });
  }

  return (
    <>
      <FilterBar
        active={account !== "" || group !== ""}
        onClearActive={() => setParams({})}
        chips={
          <>
            {account !== "" && (
              <FilterChip
                field="account"
                value={account}
                onRemove={() => update("account", "")}
              />
            )}
            {group !== "" && (
              <FilterChip
                field="group"
                value={group}
                onRemove={() => update("group", "")}
              />
            )}
            {(account !== "" || group !== "") && (
              <button type="button" onClick={() => setParams({})}>
                Clear all
              </button>
            )}
          </>
        }
      >
        <OnlineFilterField
          trim={true}
          label="Account"
          value={account}
          onChange={(value) => update("account", value)}
        />
        <OnlineFilterField
          trim={true}
          label="Group"
          value={group}
          onChange={(value) => update("group", value)}
        />
      </FilterBar>
      <output aria-label="query">{location.search}</output>
    </>
  );
}

describe("data controls", () => {
  beforeEach(() => {
    document.documentElement.removeAttribute("data-density");
  });

  it("disables a segmented option without dispatching its value", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <Segmented
        value="paper"
        options={[
          { value: "paper", label: "Paper" },
          { value: "live", label: "Live", disabled: true },
        ]}
        onChange={onChange}
      />,
    );
    const live = screen.getByRole("button", { name: "Live" });
    expect(live).toBeDisabled();
    await user.click(live);
    expect(onChange).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Paper" }));
    expect(onChange).toHaveBeenCalledExactlyOnceWith("paper");
  });

  it("exposes the canonical operator sets", () => {
    expect(OPERATORS.text.map((operator) => operator.value)).toEqual([
      "contains",
      "starts_with",
      "ends_with",
      "exact",
    ]);
    expect(OPERATORS.number.map((operator) => operator.value)).toEqual([
      "eq",
      "neq",
      "gt",
      "lt",
      "gte",
      "lte",
      "between",
    ]);
    expect(OPERATORS.time.map((operator) => operator.value)).toEqual([
      "after",
      "before",
      "between",
    ]);
  });

  it("rehydrates filters from URL params and removes chips or all filters", async () => {
    const user = userEvent.setup();
    render(
      <MemoryRouter initialEntries={["/accounts?account=ACC-1&group=G-2"]}>
        <UrlFilterHarness />
      </MemoryRouter>,
    );

    expect(screen.getByLabelText("query")).toHaveTextContent(
      "?account=ACC-1&group=G-2",
    );
    expect(screen.getByDisplayValue("ACC-1")).toBeInTheDocument();
    expect(screen.getByDisplayValue("G-2")).toBeInTheDocument();
    expect(screen.getByText("Active filters")).toBeInTheDocument();

    await user.click(
      screen.getAllByRole("button", { name: "Remove filter" })[0],
    );
    expect(screen.getByLabelText("query")).toHaveTextContent("?group=G-2");

    await user.clear(screen.getByLabelText("Group"));
    await user.type(screen.getByLabelText("Group"), "G-3");
    expect(screen.getByLabelText("query")).toHaveTextContent("?group=G-3");

    await user.click(screen.getByRole("button", { name: "Clear all filters" }));
    expect(screen.getByLabelText("query")).toHaveTextContent("");
    expect(screen.queryByText("Active filters")).not.toBeInTheDocument();
  });

  it("keeps the filter name independent of its clear action", async () => {
    const user = userEvent.setup();
    const onClear = vi.fn();
    render(
      <OnlineFilterField
        trim={true}
        label="Account"
        value="ACC-1"
        onClear={onClear}
      />,
    );

    const input = screen.getByRole("textbox", { name: "Account" });
    await user.click(screen.getByText("Account"));
    expect(input).toHaveFocus();
    await user.click(screen.getByRole("button", { name: "Clear" }));
    expect(onClear).toHaveBeenCalledOnce();
  });

  it("renders account-global filter toggles with pressed and disabled states", async () => {
    const user = userEvent.setup();
    const onToggle = vi.fn();

    const { rerender } = render(
      <OnlineFilterField
        trim={true}
        label="Account"
        value=""
        globalToggle={{
          disabled: true,
          active: false,
          onToggle,
          activeLabel: "Stop using this account globally",
          inactiveLabel: "Use this account globally",
          disabledLabel: "Enter an account first",
        }}
      />,
    );

    expect(
      screen.getByRole("button", { name: "Enter an account first" }),
    ).toBeDisabled();

    rerender(
      <AutocompleteFilterField
        trim={true}
        ariaLabel="Account"
        value="ACC-1"
        globalToggle={{
          disabled: false,
          active: true,
          onToggle,
          activeLabel: "Stop using this account globally",
          inactiveLabel: "Use this account globally",
          disabledLabel: "Enter an account first",
        }}
      />,
    );

    const toggle = screen.getByRole("button", {
      name: "Stop using this account globally",
    });
    expect(toggle).toHaveAttribute("aria-pressed", "true");

    await user.click(toggle);
    expect(onToggle).toHaveBeenCalledTimes(1);
  });

  it("copies raw IDs and deep links", async () => {
    const onIdCopy = vi.fn();
    const onLinkCopy = vi.fn();
    const user = userEvent.setup();

    render(
      <>
        <CopyIdButton
          value="ACC-001"
          title="Copy account ID"
          onCopy={onIdCopy}
        />
        <ShareLinkButton
          href="https://officer.example/accounts?account=ACC-001"
          title="Copy account link"
          onCopy={onLinkCopy}
        />
      </>,
    );

    await user.click(screen.getByRole("button", { name: "Copy account ID" }));
    await user.click(screen.getByRole("button", { name: "Copy account link" }));

    await waitFor(() => expect(onIdCopy).toHaveBeenCalledWith("ACC-001"));
    expect(onLinkCopy).toHaveBeenCalledWith(
      "https://officer.example/accounts?account=ACC-001",
    );
  });

  it("opens share and filter actions in a new tab on modifier click", () => {
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    const onCopy = vi.fn();
    const onFilter = vi.fn();

    render(
      <>
        <ShareLinkButton
          href="https://officer.example/accounts?account=ACC-001"
          title="Copy account link"
          onCopy={onCopy}
        />
        <FilterByButton
          href="https://officer.example/orders?account=ACC-001"
          title="Filter by account"
          onClick={onFilter}
        />
      </>,
    );

    const share = screen.getByRole("button", { name: "Copy account link" });
    expect(share).toHaveAttribute(
      "title",
      expect.stringContaining("Cmd-click"),
    );
    fireEvent.click(share, { ctrlKey: true });
    fireEvent.click(screen.getByRole("button", { name: "Filter by account" }), {
      metaKey: true,
    });

    expect(open).toHaveBeenNthCalledWith(
      1,
      "https://officer.example/accounts?account=ACC-001",
      "_blank",
      "noopener,noreferrer",
    );
    expect(open).toHaveBeenNthCalledWith(
      2,
      "https://officer.example/orders?account=ACC-001",
      "_blank",
      "noopener,noreferrer",
    );
    expect(onCopy).not.toHaveBeenCalled();
    expect(onFilter).not.toHaveBeenCalled();
    open.mockRestore();
  });

  it("keeps clone and copy on distinct glyphs", () => {
    const { container } = render(
      <>
        <CopyIdButton value="ORD-1" title="Copy order ID" />
        <CloneButton title="Clone order" />
      </>,
    );
    const [copySvg, cloneSvg] = Array.from(container.querySelectorAll("svg"));

    expect(copySvg.innerHTML).not.toEqual(cloneSvg.innerHTML);
    expect(
      screen.getByRole("button", { name: "Copy order ID" }),
    ).toHaveAttribute("title", "Copy order ID");
    expect(screen.getByRole("button", { name: "Clone order" })).toHaveAttribute(
      "title",
      "Clone order",
    );
  });

  it("opens venue access on a click and a glyph distinct from trading", async () => {
    const onVenueAccess = vi.fn();
    const user = userEvent.setup();
    const { container } = render(
      <>
        <TradingButton href="/trading?account=ACC-001" />
        <VenueAccessButton onClick={onVenueAccess} />
      </>,
    );
    const [tradingSvg, accessSvg] = Array.from(
      container.querySelectorAll("svg"),
    );

    expect(accessSvg.innerHTML).not.toEqual(tradingSvg.innerHTML);
    const button = screen.getByRole("button", {
      name: "Trading connection access",
    });
    expect(button).toHaveAttribute("title", "Trading connection access");
    await user.click(button);
    expect(onVenueAccess).toHaveBeenCalledOnce();
  });

  it("keeps a disabled delete from firing", async () => {
    const onDelete = vi.fn();
    const user = userEvent.setup();
    const { rerender } = render(
      <DeleteButton title="Delete ACC-001" disabled onClick={onDelete} />,
    );
    const button = screen.getByRole("button", { name: "Delete ACC-001" });

    expect(button).toBeDisabled();
    await user.click(button);
    expect(onDelete).not.toHaveBeenCalled();
    rerender(<DeleteButton title="Delete ACC-001" onClick={onDelete} />);
    expect(button).toBeEnabled();
    await user.click(button);
    expect(onDelete).toHaveBeenCalledOnce();
  });

  it("cycles sortable headers by click and keyboard", async () => {
    const user = userEvent.setup();

    function Harness() {
      const [direction, setDirection] = useState<SortDirection>("none");
      return (
        <SortableHeader
          label="Account"
          field="account"
          direction={direction}
          onSort={(_field, next) => setDirection(next)}
        />
      );
    }

    render(<Harness />);
    const header = screen.getByRole("button", { name: "Sort by Account" });
    expect(header).toHaveAttribute("aria-pressed", "false");

    await user.click(header);
    expect(header).toHaveAttribute("aria-pressed", "true");

    await user.keyboard("{Enter}");
    expect(header).toHaveAttribute("aria-pressed", "true");

    await user.keyboard(" ");
    expect(header).toHaveAttribute("aria-pressed", "false");
  });

  it("exposes sortable header direction on the table header cell", async () => {
    render(
      <table>
        <thead>
          <tr>
            <th>
              <SortableHeader
                label="Account"
                field="account"
                direction="desc"
              />
            </th>
          </tr>
        </thead>
      </table>,
    );

    await waitFor(() => {
      expect(screen.getByRole("columnheader")).toHaveAttribute(
        "aria-sort",
        "descending",
      );
    });
  });

  it.each([
    { Filter: NumberRangeFilter, operator: "eq", name: /Equals/ },
    { Filter: TimeRangeFilter, operator: "after", name: /After/ },
    { Filter: TextFilter, operator: "contains", name: /Contains/ },
  ] as const)(
    "lets the user confirm a refused $operator",
    async ({ Filter, operator, name }) => {
      const user = userEvent.setup();
      const onOperatorChange = vi.fn();
      const props = { operator, refused: true, onOperatorChange };
      if (operator === "contains") {
        const onValueChange = vi.fn();
        render(<Filter {...props} trim={true} onValueChange={onValueChange} />);
        fireEvent.change(screen.getByRole("textbox"), {
          target: { value: " desk " },
        });
        expect(onValueChange).toHaveBeenCalledWith("desk");
      } else {
        render(<Filter {...props} />);
      }

      const select = screen.getByRole("combobox");
      expect(select.textContent).toBe("");
      await user.click(select);
      await user.click(screen.getByRole("option", { name }));
      expect(onOperatorChange).toHaveBeenCalledWith(operator);
    },
  );

  it("marks inverted number ranges invalid with one message", async () => {
    const message =
      "Enter a range with the lower bound at or below the upper bound.";
    render(<NumberRangeFilter min="10" max="5" />);

    const inputs = screen.getAllByRole("textbox") as HTMLInputElement[];
    await waitFor(() => {
      expect(inputs[1]).toBeInvalid();
      expect(inputs[1].validationMessage).toBe(message);
    });
    expect(inputs[1]).toHaveAccessibleDescription(message);
    expect(inputs[0]).toBeValid();
    expect(screen.getAllByText(message)).toHaveLength(1);
  });

  it("keeps a refused bound as typed and answers it before the range", async () => {
    const user = userEvent.setup();
    const onMinChange = vi.fn();
    const onMaxChange = vi.fn();
    function Filter() {
      const [min, setMin] = useState("");
      const [max, setMax] = useState("");
      return (
        <NumberRangeFilter
          min={min}
          max={max}
          onMinChange={(value) => {
            onMinChange(value);
            setMin(value);
          }}
          onMaxChange={(value) => {
            onMaxChange(value);
            setMax(value);
          }}
        />
      );
    }
    render(<Filter />);
    const [min, max] = screen.getAllByRole("textbox");
    const invalidNumber =
      "Enter a number such as 1234.5: a point for decimals, no commas or spaces.";
    const invalidRange =
      "Enter a range with the lower bound at or below the upper bound.";
    await user.type(max, "5");
    await user.type(min, "1,000");
    expect(min).toHaveValue("1,000");
    expect(onMinChange).toHaveBeenLastCalledWith("1,000");
    expect(min).toHaveAccessibleDescription(invalidNumber);
    expect(max).toBeValid();
    expect(screen.getAllByText(invalidNumber)).toHaveLength(1);
    expect(screen.queryByText(invalidRange)).toBeNull();
    await user.clear(min);
    await user.type(min, "1000");
    expect(min).toBeValid();
    expect(max).toHaveAccessibleDescription(invalidRange);
    await user.clear(max);
    await user.type(max, "1e4");
    expect(onMaxChange).toHaveBeenLastCalledWith("1e4");
    expect(max).toHaveAccessibleDescription(invalidNumber);
    expect(screen.queryByText(invalidRange)).toBeNull();
    await user.clear(max);
    await user.type(max, "10000");
    expect(min).toBeValid();
    expect(max).toBeValid();
  });

  it("keeps both integer range bounds unsigned and steps them by whole numbers", async () => {
    const user = userEvent.setup();
    const onMinChange = vi.fn();
    const onMaxChange = vi.fn();
    render(
      <NumberRangeFilter
        integerOnly
        min="1"
        max="4"
        onMinChange={onMinChange}
        onMaxChange={onMaxChange}
      />,
    );
    const inputs = screen.getAllByRole("textbox");
    for (const input of inputs) {
      expect(input).toHaveAttribute("inputmode", "numeric");
      const previous = (input as HTMLInputElement).value;
      await user.tripleClick(input);
      await user.paste("1,25");
      expect(input).toHaveValue("1,25");
      expect(input).toHaveAccessibleDescription(
        "Enter a whole number, such as 10: digits only.",
      );
      await user.keyboard("{ArrowUp}");
      expect(input).toHaveValue("1,25");
      await user.tripleClick(input);
      await user.paste(previous);
      expect(input).toBeValid();
      await user.keyboard("{ArrowUp}");
    }
    expect(onMinChange).toHaveBeenLastCalledWith("2");
    expect(onMaxChange).toHaveBeenLastCalledWith("5");
  });

  it("marks inverted time ranges invalid", async () => {
    const { container } = render(
      <TimeRangeFilter
        from="2026-07-03T12:00"
        to="2026-07-03T10:00"
        showPresets={false}
      />,
    );

    const inputs = Array.from(
      container.querySelectorAll("input"),
    ) as HTMLInputElement[];
    await waitFor(() => {
      expect(inputs[0]).toBeInvalid();
      expect(inputs[0].validationMessage).toBe(
        "Enter a range with the lower bound at or below the upper bound.",
      );
      expect(inputs[1]).toBeInvalid();
    });
  });

  it("keeps accessible names and density-safe hit sizes", () => {
    document.documentElement.dataset.density = "terminal";
    render(
      <>
        <ActionButton icon="filter-by" title="Filter by account" />
        <ActionButton icon="view" title="Open account" size={44} />
      </>,
    );

    expect(
      screen.getByRole("button", { name: "Filter by account" }),
    ).toHaveStyle({
      width: "min(30px, var(--dens-row-action-size, 30px))",
      height: "min(30px, var(--dens-row-action-size, 30px))",
    });
    expect(screen.getByRole("button", { name: "Open account" })).toHaveStyle({
      width: "min(44px, var(--dens-row-action-size, 44px))",
      height: "min(44px, var(--dens-row-action-size, 44px))",
    });
  });
});
