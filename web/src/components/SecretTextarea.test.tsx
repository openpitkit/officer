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
import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { SecretTextarea } from "@/components/SecretTextarea";

describe("SecretTextarea", () => {
  it("masks a space-only draft until cleared or blurred and masks again after Hide", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <SecretTextarea
        trim={true}
        aria-label="API key"
        value=""
        onValueChange={onChange}
      />,
    );
    const field = screen.getByLabelText("API key");
    const mask = "*".repeat(16);
    await user.type(field, "  ");
    expect(onChange).toHaveBeenLastCalledWith("");
    expect(field).toHaveValue("  ");
    expect(screen.getByText(mask)).toBeInTheDocument();
    await user.clear(field);
    expect(screen.queryByText(mask)).toBeNull();
    await user.type(field, " ");
    await user.tab();
    expect(field).toHaveValue("");
    expect(screen.queryByText(mask)).toBeNull();
    await user.click(screen.getByRole("button", { name: "Show" }));
    await user.type(field, "   ");
    expect(screen.queryByText(mask)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Hide" }));
    expect(screen.getByText(mask)).toBeInTheDocument();
  });

  it("preserves multiline key text and disables autofill and spell checking", () => {
    const pem =
      "-----BEGIN PRIVATE KEY-----\nsecret\n-----END PRIVATE KEY-----";
    render(
      <>
        <label htmlFor="key">Private key</label>
        <SecretTextarea
          trim={false}
          id="key"
          value={pem}
          onValueChange={() => {}}
        />
      </>,
    );
    const input = screen.getByLabelText("Private key");
    expect(input.tagName).toBe("TEXTAREA");
    expect(input).toHaveValue(pem);
    expect(screen.getByText("*".repeat(16))).toBeInTheDocument();
    expect(input).toHaveAttribute("rows", "5");
    expect(input).toHaveClass("resize-none", "font-mono", "text-xs");
    expect(input).toHaveAttribute("autocomplete", "off");
    expect(input).toHaveAttribute("autocorrect", "off");
    expect(input).toHaveAttribute("spellcheck", "false");
  });

  it("forwards input changes and field attributes", async () => {
    const onChange = vi.fn();
    function Form() {
      const [value, setValue] = useState("");
      return (
        <SecretTextarea
          trim={false}
          placeholder="Keep stored key"
          required
          value={value}
          onValueChange={(next) => {
            setValue(next);
            onChange(next);
          }}
        />
      );
    }
    render(<Form />);
    const input = screen.getByPlaceholderText("Keep stored key");
    expect(input).toBeRequired();
    await userEvent.setup().type(input, "first{Enter}second");
    expect(onChange).toHaveBeenLastCalledWith("first\nsecond");
  });

  it("prevents editing while disabled", async () => {
    const onChange = vi.fn();
    render(
      <SecretTextarea
        trim={false}
        disabled
        value="stored"
        onValueChange={onChange}
      />,
    );
    const input = screen.getByRole("textbox");
    expect(input).toBeDisabled();
    await userEvent.setup().type(input, "new");
    expect(onChange).not.toHaveBeenCalled();
  });
});
