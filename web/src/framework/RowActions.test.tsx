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

import { render, screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";

import { AuthProvider } from "./auth/AuthProvider";
import { allowAllAuth } from "./auth/defaultAuth";
import { RowActions } from "./RowActions";
import { registerRowAction, unregisterRowAction } from "./registries/actions";

afterEach(() => {
  unregisterRowAction("review-test-order");
});

it("requires a matching anyPermission right for a row action", () => {
  registerRowAction({
    id: "review-test-order",
    kind: "test-order",
    order: 1,
    permission: "orders.read",
    anyPermission: ["orders.approve", "orders.reject"],
    render: () => <button type="button">Review order</button>,
  });

  const view = (rights: string[]) => (
    <AuthProvider
      user={null}
      visibility={allowAllAuth.visibility}
      hasPermission={(right) => rights.includes(right)}
      can={allowAllAuth.can}
    >
      <RowActions kind="test-order" row={{}} ctx={{}} />
    </AuthProvider>
  );

  const { rerender } = render(view(["orders.read"]));
  expect(screen.queryByRole("button", { name: "Review order" })).toBeNull();

  rerender(view(["orders.read", "orders.reject"]));
  expect(
    screen.getByRole("button", { name: "Review order" }),
  ).toBeInTheDocument();

  rerender(view(["orders.reject"]));
  expect(screen.queryByRole("button", { name: "Review order" })).toBeNull();
});
