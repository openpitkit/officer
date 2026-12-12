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

import { screen } from "@testing-library/react";
import { I18nextProvider } from "react-i18next";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { SpotFundsModeCards } from "@/components/SpotFundsModeCards";
import i18n from "@/i18n";
import { renderWithApi } from "@/test/apiClient";

function renderCards(auth?: { can: (routeId: string) => boolean }) {
  return renderWithApi(
    <I18nextProvider i18n={i18n}>
      <SpotFundsModeCards
        label="Funds mode"
        value="enforce"
        stored={null}
        onChange={vi.fn()}
      />
    </I18nextProvider>,
    { auth },
  );
}

describe("SpotFundsModeCards", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
  });

  it("offers the mode choice when the host allows the put", () => {
    renderCards();

    expect(
      screen.getByRole("radiogroup", { name: "Funds mode" }),
    ).toBeVisible();
  });

  it.each([
    [
      "Review with hold",
      "The order waits for your decision with the full amount held, and the hold stays after confirmation. Available funds can go negative.",
    ],
    [
      "Review without hold",
      "The order waits for your decision with nothing held. After confirmation, available funds can go negative.",
    ],
    [
      "Accounting without blocking",
      /^Missing funds do not stop the order, .*; other limits still apply\. Balances and positions can go negative\. Accounting starts from zero: .* not imported\.$/,
    ],
  ])("keeps the risk of %s on its card", (name, risk) => {
    renderCards();

    expect(screen.getByRole("radio", { name })).toHaveAccessibleDescription(
      risk,
    );
  });

  it.each([
    {
      language: "en",
      links: [
        [
          "Details Check funds",
          "https://officer.openpit.dev/how-it-works/fund-check-modes/?officer#check-funds",
        ],
        [
          "Details Review with hold",
          "https://officer.openpit.dev/how-it-works/fund-check-modes/?officer#review-with-hold",
        ],
        [
          "Details Review without hold",
          "https://officer.openpit.dev/how-it-works/fund-check-modes/?officer#review-without-hold",
        ],
        [
          "Details Accounting without blocking",
          "https://officer.openpit.dev/how-it-works/fund-check-modes/?officer#accounting-without-blocking",
        ],
      ],
    },
    {
      language: "ru",
      links: [
        [
          "Подробнее Проверять средства",
          "https://officer.openpit.dev/ru/how-it-works/fund-check-modes/?officer#check-funds",
        ],
        [
          "Подробнее Ревью с удержанием",
          "https://officer.openpit.dev/ru/how-it-works/fund-check-modes/?officer#review-with-hold",
        ],
        [
          "Подробнее Ревью без удержания",
          "https://officer.openpit.dev/ru/how-it-works/fund-check-modes/?officer#review-without-hold",
        ],
        [
          "Подробнее Учёт без блокировок",
          "https://officer.openpit.dev/ru/how-it-works/fund-check-modes/?officer#accounting-without-blocking",
        ],
      ],
    },
  ])(
    "links each mode to its own section of the article in $language",
    async ({ language, links }) => {
      await i18n.changeLanguage(language);
      renderCards();

      expect(screen.getAllByRole("link")).toHaveLength(links.length);
      for (const [name, href] of links) {
        expect(screen.getByRole("link", { name })).toHaveAttribute(
          "href",
          href,
        );
      }
    },
  );

  it("renders no change control when limits.spot-funds-limit-mode.put is denied", () => {
    renderCards({
      can: (routeId) => routeId !== "limits.spot-funds-limit-mode.put",
    });

    expect(screen.queryByRole("radiogroup")).not.toBeInTheDocument();
  });
});
