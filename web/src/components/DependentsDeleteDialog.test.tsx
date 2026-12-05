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

import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nextProvider } from "react-i18next";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { DependentsDeleteDialog } from "@/components/DependentsDeleteDialog";
import { ApiError } from "@/framework/api/createApiClient";
import i18n from "@/i18n";

const title = "Delete desk member?";
const dependentsTitle = "This member has dependents";
const dependentsError = new ApiError(
  "Cannot delete a member with dependents",
  "has_dependents",
  409,
  [
    { kind: "orders", count: 3 },
    { kind: "limits", count: 7 },
  ],
);

function renderDeleteDialog({
  allowForce,
  onDelete,
}: {
  allowForce: boolean;
  onDelete: (force: boolean) => Promise<void>;
}) {
  const onOpenChange = vi.fn();
  const onDone = vi.fn();
  render(
    <I18nextProvider i18n={i18n}>
      <DependentsDeleteDialog
        open
        onOpenChange={onOpenChange}
        onDone={onDone}
        title={title}
        description="Removes this member from the desk."
        cancelLabel="Cancel"
        submitLabel="Delete"
        forceSubmitLabel="Force delete"
        dependentsTitle={dependentsTitle}
        dependentLabel={(kind) => `Desk ${kind}`}
        allowForce={allowForce}
        onDelete={onDelete}
      />
    </I18nextProvider>,
  );
  const dialog = within(screen.getByRole("alertdialog", { name: title }));
  return { dialog, onOpenChange, onDone };
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

describe("DependentsDeleteDialog", () => {
  it("closes after a successful delete without force", async () => {
    const user = userEvent.setup();
    let finishDelete!: () => void;
    const pending = new Promise<void>((resolve) => {
      finishDelete = resolve;
    });
    const onDelete = vi.fn(() => pending);
    const { dialog, onOpenChange, onDone } = renderDeleteDialog({
      allowForce: true,
      onDelete,
    });

    expect(
      dialog.queryByRole("button", { name: "Force delete" }),
    ).not.toBeInTheDocument();
    const submit = dialog.getByRole("button", { name: "Delete" });
    await user.click(submit);

    expect(onDelete).toHaveBeenCalledExactlyOnceWith(false);
    expect(submit).toBeDisabled();
    expect(dialog.getByRole("button", { name: "Cancel" })).toBeDisabled();
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(onDone).not.toHaveBeenCalled();

    await act(async () => finishDelete());

    expect(onOpenChange).toHaveBeenCalledExactlyOnceWith(false);
    expect(onDone).toHaveBeenCalledOnce();
  });

  it("ignores Escape while a delete is in flight", async () => {
    const user = userEvent.setup();
    let finishDelete!: () => void;
    const pending = new Promise<void>((resolve) => {
      finishDelete = resolve;
    });
    const onDelete = vi.fn(() => pending);
    const { dialog, onOpenChange, onDone } = renderDeleteDialog({
      allowForce: true,
      onDelete,
    });

    await user.click(dialog.getByRole("button", { name: "Delete" }));
    expect(onDelete).toHaveBeenCalledOnce();

    await user.keyboard("{Escape}");

    expect(onOpenChange).not.toHaveBeenCalled();
    expect(onDone).not.toHaveBeenCalled();
    expect(
      screen.getByRole("alertdialog", { name: title }),
    ).toBeInTheDocument();

    await act(async () => finishDelete());

    expect(onOpenChange).toHaveBeenCalledExactlyOnceWith(false);
    expect(onDone).toHaveBeenCalledOnce();
  });

  it("shows dependent labels and counts when force is disabled", async () => {
    const user = userEvent.setup();
    const onDelete = vi.fn().mockRejectedValue(dependentsError);
    const { dialog, onOpenChange, onDone } = renderDeleteDialog({
      allowForce: false,
      onDelete,
    });

    await user.click(dialog.getByRole("button", { name: "Delete" }));

    expect(await dialog.findByText(dependentsTitle)).toBeInTheDocument();
    const list = within(dialog.getByRole("list"));
    expect(list.getByText("3").closest("li")).toHaveTextContent("Desk orders");
    expect(list.getByText("7").closest("li")).toHaveTextContent("Desk limits");
    expect(dialog.queryByRole("alert")).not.toBeInTheDocument();
    expect(
      dialog.queryByRole("button", { name: "Force delete" }),
    ).not.toBeInTheDocument();
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(onDone).not.toHaveBeenCalled();
  });

  it("retries with force when allowed", async () => {
    const user = userEvent.setup();
    const onDelete = vi
      .fn()
      .mockRejectedValueOnce(dependentsError)
      .mockResolvedValueOnce(undefined);
    const { dialog, onDone } = renderDeleteDialog({
      allowForce: true,
      onDelete,
    });

    await user.click(dialog.getByRole("button", { name: "Delete" }));
    const force = await dialog.findByRole("button", { name: "Force delete" });
    await user.click(force);

    expect(onDelete.mock.calls).toEqual([[false], [true]]);
    expect(onDone).toHaveBeenCalledOnce();
  });

  it("shows the error banner for a different API error", async () => {
    const user = userEvent.setup();
    const message = "This member cannot be deleted with your permissions";
    const onDelete = vi
      .fn()
      .mockRejectedValue(new ApiError(message, "forbidden", 403));
    const { dialog, onOpenChange, onDone } = renderDeleteDialog({
      allowForce: true,
      onDelete,
    });

    await user.click(dialog.getByRole("button", { name: "Delete" }));

    expect(await dialog.findByRole("alert")).toHaveTextContent(message);
    expect(dialog.queryByRole("list")).not.toBeInTheDocument();
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(onDone).not.toHaveBeenCalled();
  });
});
