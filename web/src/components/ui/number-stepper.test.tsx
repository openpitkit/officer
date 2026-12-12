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

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { NumberStepper } from "@/components/ui/number-stepper";

const INVALID_NUMBER =
  "Enter a number such as 1234.5: a point for decimals, no commas or spaces.";
const INVALID_WHOLE_NUMBER = "Enter a whole number, such as 10: digits only.";
const SIGN_NOT_ALLOWED = "Enter the number without a plus or minus sign.";

/** The field refuses its text, says why once, and links the message. */
function expectRefused(input: HTMLElement, message: string) {
  expect(input).toBeInvalid();
  expect(input).toHaveAttribute("aria-invalid", "true");
  expect(input).toHaveProperty("validationMessage", message);
  expect(screen.getAllByText(message)).toHaveLength(1);
  expect(input).toHaveAccessibleDescription(message);
}

function expectAccepted(input: HTMLElement) {
  expect(input).toBeValid();
  expect(input).not.toHaveAttribute("aria-invalid");
  expect(input).not.toHaveAttribute("aria-describedby");
}

describe("NumberStepper", () => {
  it("keeps a non-decimal text as typed and reports it to its owner", async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();

    render(<NumberStepper aria-label="Amount" value="" onChange={onChange} />);

    const input = screen.getByRole("textbox", { name: "Amount" });
    await user.type(input, "12a.3b");

    expect(input).toHaveValue("12a.3b");
    expect(onChange.mock.calls.map(([value]) => value)).toEqual([
      "1",
      "12",
      "12a",
      "12a.",
      "12a.3",
      "12a.3b",
    ]);
    expectRefused(input, INVALID_NUMBER);
    await user.clear(input);
    await user.type(input, "12.3");
    expect(input).toHaveValue("12.3");
    expectAccepted(input);
    await user.paste("4x5");
    expect(input).toHaveValue("12.34x5");
    expect(onChange).toHaveBeenLastCalledWith("12.34x5");
    expectRefused(input, INVALID_NUMBER);
  });

  it("never turns a refused text into another number", async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();
    render(
      <NumberStepper aria-label="Amount" value="1000" onChange={onChange} />,
    );
    const input = screen.getByRole("textbox", { name: "Amount" });
    await user.tripleClick(input);
    await user.paste("1,234.50");
    expect(input).toHaveValue("1,234.50");
    expect(onChange).toHaveBeenCalledExactlyOnceWith("1,234.50");
    expectRefused(input, INVALID_NUMBER);
    for (const text of ["1e3", "1.234,50"]) {
      await user.clear(input);
      await user.type(input, text);
      expect(input).toHaveValue(text);
      expect(onChange).toHaveBeenLastCalledWith(text);
      expectRefused(input, INVALID_NUMBER);
    }
  });

  it.each(["-", "+", ".", "-.", "+."])(
    "allows editing the incomplete decimal prefix %j without accepting it as a number",
    async (prefix) => {
      const onChange = vi.fn();
      const user = userEvent.setup();
      render(
        <NumberStepper
          aria-label="Amount"
          value=""
          valueType="quantity"
          onChange={onChange}
        />,
      );
      const input = screen.getByRole("textbox", { name: "Amount" });
      await user.type(input, prefix);
      expect(input).toHaveValue(prefix);
      expect(input).toBeInvalid();
      await user.type(input, "5");
      expect(input).toHaveValue(`${prefix}5`);
      expect(input).toBeValid();
    },
  );

  it("keeps invalid externally supplied data visible and invalid", async () => {
    render(
      <NumberStepper aria-label="Amount" value="word" onChange={vi.fn()} />,
    );
    const input = screen.getByRole("textbox", { name: "Amount" });
    expect(input).toHaveValue("word");
    await waitFor(() => expect(input).toBeInvalid());
    expectRefused(input, INVALID_NUMBER);
  });

  it("preserves pasted decimal precision and refuses misplaced separators or exponents", async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();
    render(<NumberStepper aria-label="Amount" value="" onChange={onChange} />);
    const input = screen.getByRole("textbox", { name: "Amount" });
    const exact = "0.0000000000000123456789012345";
    await user.click(input);
    await user.paste(exact);
    expect(input).toHaveValue(exact);
    expect(onChange).toHaveBeenLastCalledWith(exact);
    onChange.mockClear();
    for (const invalid of ["12.3.4", "1e3", "1,2.5", "2-3", " 12 "]) {
      await user.tripleClick(input);
      await user.paste(invalid);
      expect(input).toHaveValue(invalid);
      expect(onChange).toHaveBeenLastCalledWith(invalid);
      expectRefused(input, INVALID_NUMBER);
    }
  });

  it.each([
    { integerOnly: false, pasted: "1\u202f185.25", expected: "1185.25" },
    {
      integerOnly: false,
      pasted: "12\u202f185\u202f000",
      expected: "12185000",
    },
    { integerOnly: true, pasted: "1\u202f185", expected: "1185" },
  ])("pastes a grouped number $pasted as $expected", async (testCase) => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <NumberStepper
        aria-label="Amount"
        value=""
        integerOnly={testCase.integerOnly}
        onChange={onChange}
      />,
    );
    const input = screen.getByRole("textbox", { name: "Amount" });
    await user.click(input);
    await user.paste(testCase.pasted);

    expect(input).toHaveValue(testCase.expected);
    expect(onChange).toHaveBeenCalledExactlyOnceWith(testCase.expected);
  });

  it.each([
    { integerOnly: false, message: INVALID_NUMBER },
    { integerOnly: true, message: INVALID_WHOLE_NUMBER },
  ])(
    "refuses a broken grouping with integerOnly=$integerOnly",
    async ({ integerOnly, message }) => {
      const user = userEvent.setup();
      const onChange = vi.fn();
      render(
        <NumberStepper
          aria-label="Amount"
          value=""
          integerOnly={integerOnly}
          onChange={onChange}
        />,
      );
      const input = screen.getByRole("textbox", { name: "Amount" });
      for (const text of [
        "1\u202f18",
        "1234\u202f567",
        "\u202f123",
        "123\u202f",
        "1\u202f\u202f234",
        "\u202f",
      ]) {
        await user.clear(input);
        await user.paste(text);
        expect(input).toHaveProperty("value", text);
        expect(onChange).toHaveBeenLastCalledWith(text);
        expectRefused(input, message);
      }
    },
  );

  it.each([
    { separator: ".", accepted: true },
    { separator: ",", accepted: false },
  ])(
    "keeps sequential $separator decimal entry exact",
    async ({ separator, accepted }) => {
      const onChange = vi.fn();
      const user = userEvent.setup();
      render(
        <NumberStepper aria-label="Amount" value="" onChange={onChange} />,
      );
      const input = screen.getByRole("textbox", { name: "Amount" });
      await user.type(input, `1${separator}25`);
      expect(input).toHaveValue(`1${separator}25`);
      expect(onChange.mock.calls.map(([value]) => value)).toEqual([
        "1",
        `1${separator}`,
        `1${separator}2`,
        `1${separator}25`,
      ]);
      if (accepted) {
        expectAccepted(input);
      } else {
        expectRefused(input, INVALID_NUMBER);
      }
    },
  );

  it.each(["price", "quantity"] as const)(
    "keeps pasted signed %s decimals without losing precision",
    async (valueType) => {
      const onChange = vi.fn();
      const user = userEvent.setup();
      render(
        <NumberStepper
          aria-label="Amount"
          value=""
          valueType={valueType}
          onChange={onChange}
        />,
      );
      const input = screen.getByRole("textbox", { name: "Amount" });
      for (const sign of ["-", "+"]) {
        const exact = `${sign}12345678901234567890.000000000000012345`;
        await user.clear(input);
        await user.paste(exact);
        expect(input).toHaveValue(exact);
        expect(onChange).toHaveBeenLastCalledWith(exact);
        expectAccepted(input);
        const comma = exact.replace(".", ",");
        await user.clear(input);
        await user.paste(comma);
        expect(input).toHaveValue(comma);
        expect(onChange).toHaveBeenLastCalledWith(comma);
        expectRefused(input, INVALID_NUMBER);
      }
    },
  );

  it("accepts only ASCII digits for whole numbers and keeps any other text refused", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <NumberStepper
        aria-label="Count"
        value=""
        integerOnly
        onChange={onChange}
      />,
    );
    const input = screen.getByRole("textbox", { name: "Count" });
    expect(input).toHaveAttribute("inputmode", "numeric");
    await user.type(input, "0123456789");
    expect(input).toHaveValue("0123456789");
    onChange.mockClear();
    expectAccepted(input);
    for (const invalid of [",", ".", "+", "-", "e", "١"]) {
      await user.clear(input);
      await user.type(input, `12${invalid}`);
      expect(input).toHaveValue(`12${invalid}`);
      expect(onChange).toHaveBeenLastCalledWith(`12${invalid}`);
      expectRefused(input, INVALID_WHOLE_NUMBER);
    }
    for (const invalid of ["1e3", "1.5", "1,25", "-2", "+2", " 2 ", "2x3"]) {
      await user.tripleClick(input);
      await user.paste(invalid);
      expect(input).toHaveValue(invalid);
      expect(onChange).toHaveBeenLastCalledWith(invalid);
      expectRefused(input, INVALID_WHOLE_NUMBER);
    }
  });

  it("steps whole numbers without fractions or negative counts", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <NumberStepper
        aria-label="Count"
        value=""
        integerOnly
        min={null}
        onChange={onChange}
      />,
    );
    const input = screen.getByRole("textbox", { name: "Count" });
    await user.click(input);
    await user.keyboard("{ArrowUp}");
    expect(input).toHaveValue("1");
    await user.click(screen.getByRole("button", { name: "Increase" }));
    expect(input).toHaveValue("2");
    await user.click(input);
    await user.keyboard("{ArrowDown}{ArrowDown}{ArrowDown}");
    expect(input).toHaveValue("0");
    expect(onChange).toHaveBeenLastCalledWith("0");
  });

  it("syncs external values and validity after a comma edit and clear", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    const onClear = vi.fn();
    const { rerender } = render(
      <NumberStepper
        aria-label="Amount"
        value=""
        onChange={onChange}
        onClear={onClear}
      />,
    );
    const input = screen.getByRole("textbox", { name: "Amount" });
    await user.type(input, "1,25");
    expectRefused(input, INVALID_NUMBER);
    rerender(
      <NumberStepper
        aria-label="Amount"
        value="2.50"
        onChange={onChange}
        onClear={onClear}
        customValidity="Range error"
      />,
    );
    await waitFor(() => expect(input).toHaveValue("2.50"));
    expectRefused(input, "Range error");
    expect(screen.queryByText(INVALID_NUMBER)).toBeNull();
    await user.keyboard("{ArrowUp}");
    expect(input).toHaveValue("2.50");
    await user.click(screen.getByRole("button", { name: "Clear field" }));
    expect(onClear).toHaveBeenCalledOnce();
    expect(input).toHaveValue("");
    rerender(
      <NumberStepper
        aria-label="Amount"
        value="3"
        onChange={onChange}
        integerOnly
      />,
    );
    await waitFor(() => expect(input).toHaveValue("3"));
    expect(input).toBeValid();
    rerender(
      <NumberStepper
        aria-label="Amount"
        value="3.5"
        onChange={onChange}
        integerOnly
      />,
    );
    await waitFor(() => expect(input).toBeInvalid());
    expectRefused(input, INVALID_WHOLE_NUMBER);
    await user.keyboard("{ArrowUp}");
    expect(input).toHaveValue("3.5");
  });

  it("keeps refused text and does not step it until corrected", async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();
    render(<NumberStepper aria-label="Amount" value="" onChange={onChange} />);
    const input = screen.getByRole("textbox", { name: "Amount" });
    await user.type(input, "1e3");
    expect(onChange.mock.calls).toEqual([["1"], ["1e"], ["1e3"]]);
    await user.keyboard("{ArrowUp}{ArrowDown}");
    await user.click(screen.getByRole("button", { name: "Increase" }));
    await user.click(screen.getByRole("button", { name: "Decrease" }));
    expect(input).toHaveValue("1e3");
    expect(onChange).toHaveBeenCalledTimes(3);
    for (const text of [
      "1e3",
      "10,000",
      "1._2",
      "12 x",
      " ",
      " 5",
      "5 ",
      "\u202f",
    ]) {
      await user.clear(input);
      await user.paste(text);
      expect(input).toHaveValue(text);
      expect(onChange).toHaveBeenLastCalledWith(text);
      expectRefused(input, INVALID_NUMBER);
    }
    for (const text of ["-5", "-0", "-.5"]) {
      await user.clear(input);
      await user.paste(text);
      expect(input).toHaveValue(text);
      expect(onChange).toHaveBeenLastCalledWith(text);
      expectRefused(input, SIGN_NOT_ALLOWED);
    }
    for (const [text, kept] of [
      ["1\u202f185\u202f000.25", "1185000.25"],
      ["+0010.50", "+0010.50"],
    ]) {
      await user.clear(input);
      await user.paste(text);
      expect(input).toHaveValue(kept);
      expect(onChange).toHaveBeenLastCalledWith(kept);
      expectAccepted(input);
    }
    await user.clear(input);
    expect(onChange).toHaveBeenLastCalledWith("");
    expectAccepted(input);
  });

  it("shows one message and keeps the description its owner gave", async () => {
    const user = userEvent.setup();
    render(
      <>
        <NumberStepper
          aria-label="Amount"
          aria-describedby="hint"
          value=""
          customValidity="Owner refusal"
          onChange={vi.fn()}
        />
        <p id="hint">Hint</p>
      </>,
    );
    const input = screen.getByRole("textbox", { name: "Amount" });
    expect(input).toHaveAccessibleDescription("Hint Owner refusal");
    expect(screen.queryByText(INVALID_NUMBER)).toBeNull();
    await user.type(input, "1e3");
    expect(input).toHaveAccessibleDescription(`Hint ${INVALID_NUMBER}`);
    expect(screen.getAllByText(INVALID_NUMBER)).toHaveLength(1);
    expect(screen.queryByText("Owner refusal")).toBeNull();
  });

  it("carries its owner's invalid mark and still steps", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <NumberStepper
        aria-label="Amount"
        aria-invalid
        value="5"
        onChange={onChange}
      />,
    );
    const input = screen.getByRole("textbox", { name: "Amount" });
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input).toHaveProperty("validationMessage", "");
    await user.type(input, "{ArrowUp}");
    expect(onChange).toHaveBeenLastCalledWith("6");
  });

  it("commits empty and decimal values", async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();

    render(<NumberStepper aria-label="Amount" value="" onChange={onChange} />);

    const input = screen.getByRole("textbox", { name: "Amount" });
    await user.type(input, "12.5");
    await user.clear(input);

    expect(onChange).toHaveBeenNthCalledWith(1, "1");
    expect(onChange).toHaveBeenNthCalledWith(2, "12");
    expect(onChange).toHaveBeenNthCalledWith(3, "12.");
    expect(onChange).toHaveBeenNthCalledWith(4, "12.5");
    expect(onChange).toHaveBeenLastCalledWith("");
    expect(input).toBeValid();
  });

  it("refuses a minus and leaves a plus to its owner for a number that cannot be negative", async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();

    render(<NumberStepper aria-label="Amount" value="" onChange={onChange} />);

    const input = screen.getByRole("textbox", { name: "Amount" });
    await user.type(input, "+0.50");
    expect(input).toHaveValue("+0.50");
    expect(onChange).toHaveBeenLastCalledWith("+0.50");
    expectAccepted(input);
    await user.clear(input);
    await user.type(input, "-0.50");
    expect(input).toHaveValue("-0.50");
    expect(onChange).toHaveBeenLastCalledWith("-0.50");
    expectRefused(input, SIGN_NOT_ALLOWED);
  });

  it.each(["price", "quantity"] as const)(
    "accepts a negative %s and steps below zero without a separate sign flag",
    async (valueType) => {
      const onChange = vi.fn();
      const user = userEvent.setup();
      render(
        <NumberStepper
          aria-label="Value"
          value=""
          valueType={valueType}
          onChange={onChange}
        />,
      );
      const input = screen.getByRole("textbox", { name: "Value" });
      await user.type(input, "-0.50");
      expect(input).toHaveValue("-0.50");
      expect(input).toBeValid();
      await user.clear(input);
      await user.type(input, "0");
      await user.keyboard("{ArrowDown}");
      expect(input).toHaveValue("-0.1");
      expect(onChange).toHaveBeenLastCalledWith("-0.1");
      await user.tripleClick(input);
      await user.paste("-12.500000000000001");
      expect(input).toHaveValue("-12.500000000000001");
    },
  );
});
