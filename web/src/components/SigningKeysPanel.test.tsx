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
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { SigningKeysStatus } from "@/api/types";
import {
  SigningKeysPanel,
  useSigningKeysPanel,
} from "@/components/SigningKeysPanel";
import i18n from "@/i18n";
import { renderWithApi } from "@/test/apiClient";

const status: SigningKeysStatus = {
  keys: [
    {
      keyId: "panel-key-id",
      alg: "ed25519",
      fingerprint: "ab:cd:ef:01",
      createdAt: "2026-01-01T00:00:00Z",
      active: true,
    },
  ],
  eSignEnabled: true,
};

function Harness() {
  const controller = useSigningKeysPanel();
  return <SigningKeysPanel controller={controller} />;
}

function renderPanel(denied: string[], fetched: SigningKeysStatus = status) {
  const fetchSigningKeys = vi.fn().mockResolvedValue(fetched);
  renderWithApi(<Harness />, {
    api: { fetchSigningKeys },
    auth: { can: (id) => !denied.includes(id) },
  });
  return { fetchSigningKeys };
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

describe("SigningKeysPanel split rights", () => {
  it.each(["signing.keys.list.get", "signing.config.get"])(
    "sends no keys read and shows no key status when %s is denied",
    async (denied) => {
      const { fetchSigningKeys } = renderPanel([denied]);
      await new Promise((resolve) => setTimeout(resolve, 0));

      // The one fetch issues both GETs, so it needs both routes.
      expect(fetchSigningKeys).not.toHaveBeenCalled();
      expect(screen.queryByText("Active key")).toBeNull();
      expect(screen.queryByText("panel-key-id")).toBeNull();
      expect(screen.queryByRole("status")).toBeNull();
      expect(screen.queryByText("Generate or import")).toBeNull();
      expect(screen.queryByText("Electronic signature")).toBeNull();
    },
  );

  it("keeps Import when Generate is denied", async () => {
    renderPanel(["signing.keys.generate.post"]);

    expect(await screen.findByText("Generate or import")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Import" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Generate" })).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Generate new key" }),
    ).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Import your key" }),
    ).toBeNull();
  });

  it("keeps Generate when Import is denied", async () => {
    renderPanel(["signing.keys.import.post"]);

    expect(
      await screen.findByRole("button", { name: "Generate" }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Import" })).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Import your key" }),
    ).toBeNull();
  });

  it("drops the generate or import card when both are denied", async () => {
    renderPanel(["signing.keys.generate.post", "signing.keys.import.post"]);

    expect(await screen.findByText("Active key")).toBeInTheDocument();
    expect(screen.queryByText("Generate or import")).toBeNull();
    expect(screen.getByText("Electronic signature")).toBeInTheDocument();
  });

  it("keeps the e-sign status without its toggle when signing.config.put is denied", async () => {
    renderPanel(["signing.config.put"]);

    expect(await screen.findByText("panel-key-id")).toBeInTheDocument();
    expect(screen.getByText("Electronic signature")).toBeInTheDocument();
    expect(screen.queryByRole("checkbox")).toBeNull();
    expect(screen.getByText("Generate or import")).toBeInTheDocument();
    // Signing is on in the fixture: the absent warning is the on state.
    expect(screen.queryByText(/Envelopes go out unsigned/)).toBeNull();
  });

  it("shows the unsigned warning without the toggle when signing is off and signing.config.put is denied", async () => {
    renderPanel(["signing.config.put"], { ...status, eSignEnabled: false });

    expect(await screen.findByText("panel-key-id")).toBeInTheDocument();
    expect(screen.getByText("Electronic signature")).toBeInTheDocument();
    expect(screen.getByText(/Envelopes go out unsigned/)).toBeInTheDocument();
    expect(screen.queryByRole("checkbox")).toBeNull();
  });

  it("keeps the key status without the public key export when its route is denied", async () => {
    renderPanel(["signing.keys.active-public.get"]);

    expect(await screen.findByText("panel-key-id")).toBeInTheDocument();
    expect(screen.queryByText("Export public key")).toBeNull();
    expect(screen.getByText("Electronic signature")).toBeInTheDocument();
  });
});
