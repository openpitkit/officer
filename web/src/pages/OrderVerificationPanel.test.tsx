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

import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ApiError } from "@/framework";
import type {
  EventReproduction,
  OrderEvent,
  PublicKeyMaterial,
} from "@/api/types";
import i18n from "@/i18n";
import { setAccountScope } from "@/lib/accountScope";
import { OrderVerificationPanel } from "@/pages/OrderVerificationPanel";
import { renderWithApi } from "@/test/apiClient";

// A minimal but complete event body for the reproduction bundle.
const sampleEvent: OrderEvent = {
  id: "evt-repro-1",
  order: "ord-repro-1",
  at: "2026-06-24T00:00:00Z",
  type: "submitted",
  source: "api",
  signed: true,
  alg: "ed25519",
};

// --- base64 helpers matching the panel's own decoders --------------------

function bytesToBase64Std(bytes: Uint8Array): string {
  let s = "";
  for (const b of bytes) {
    s += String.fromCharCode(b);
  }
  return btoa(s);
}

function bytesToBase64Url(bytes: Uint8Array): string {
  return bytesToBase64Std(bytes)
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
}

// A signed envelope with the exact bytes recoverable from its base64url form, plus the
// raw-base64 public key and canonical bytes the panel receives from the server.
interface SignedFixture {
  envelope: string;
  canonical: string;
  signature: string;
  rawPublicKey: string;
  keyId: string;
}

// buildSignedEnvelope produces a real Ed25519-signed envelope. The canonical bytes
// are JSON.stringify(approval) (the wire form the Go server marshals), the
// envelope embeds those exact bytes as its "approval" value, and the signature
// covers them - so the panel's substring extractor recovers the signed bytes
// byte-for-byte, exactly as production does.
async function buildSignedEnvelope(
  keyId: string,
  overrides: Record<string, unknown> = {},
): Promise<SignedFixture> {
  const pair = (await crypto.subtle.generateKey({ name: "Ed25519" }, true, [
    "sign",
    "verify",
  ])) as CryptoKeyPair;
  const rawPub = new Uint8Array(
    await crypto.subtle.exportKey("raw", pair.publicKey),
  );

  const approval = {
    version: 1,
    mode: "immediate",
    requestType: "submit",
    orderId: "ord-repro-1",
    instrument: "AAPL/USD",
    side: "buy",
    quantity: "10",
    amountKind: "quantity",
    orderType: "limit",
    limitPrice: "150.25",
    accountId: "acc-1",
    verdict: "accept",
    policySummary: "accepted",
    estimatePrice: "150.25",
    issuedAt: "2026-06-24T00:00:00Z",
    keyId,
    alg: "ed25519",
    ...overrides,
  };
  const canonical = JSON.stringify(approval);
  const sigBytes = new Uint8Array(
    await crypto.subtle.sign(
      { name: "Ed25519" },
      pair.privateKey,
      new TextEncoder().encode(canonical),
    ),
  );
  const signature = bytesToBase64Std(sigBytes);
  // Build the envelope by string concatenation so the "approval" value is the
  // EXACT canonical bytes (a JSON.stringify of the envelope would preserve them
  // too, but concatenation makes the byte-identity explicit for this test).
  const envJson =
    approval.alg === "none"
      ? '{"approval":' + canonical + ',"alg":"none"}'
      : `{"approval":${canonical},"signature":${JSON.stringify(
          signature,
        )},"keyId":${JSON.stringify(keyId)},"alg":"ed25519"}`;
  const envelope = bytesToBase64Url(new TextEncoder().encode(envJson));
  return {
    envelope,
    canonical,
    signature,
    rawPublicKey: bytesToBase64Std(rawPub),
    keyId,
  };
}

// A submit-request reproduction bundle keyed to the fixture's signed envelope.
function submitBundleFrom(fixture: SignedFixture): EventReproduction {
  return {
    requestType: "submit",
    event: sampleEvent,
    attestation: {
      signedEnvelope: fixture.envelope,
      keyId: fixture.keyId,
      alg: "ed25519",
      requestType: "submit",
      mode: "immediate",
      issuedAt: "2026-06-24T00:00:00Z",
      signed: true,
    },
    request: {
      requestType: "submit",
      orderId: "ord-repro-1",
      eventId: "evt-repro-1",
      instrument: "AAPL/USD",
      side: "buy",
      quantity: "10",
      amountKind: "quantity",
      orderType: "limit",
      limitPrice: "150.25",
      priceCurrency: "USD",
      accountId: "acc-1",
      verdict: "accept",
      result: null,
    },
    response: {
      submitResponse: {
        signedApproval: fixture.envelope,
        keyId: fixture.keyId,
        id: "ord-repro-1",
        verdict: "accept",
        reasons: [],
        reviews: [],
      },
      executionReport: null,
      confirm: null,
      cancel: null,
      reviewConfirm: null,
      reviewForce: null,
      reviewCancel: null,
    },
    canonicalApproval: fixture.canonical,
    publicKey: {
      keyId: fixture.keyId,
      alg: "ed25519",
      format: "pem-pkcs8",
      key: "PEM-PLACEHOLDER",
    },
    eSign: { alg: "ed25519", noESign: false, signed: true },
    signature: fixture.signature,
    reason: "",
  };
}

// An execution-report reproduction bundle for a fill event: exercises a
// non-submit request type end-to-end (its own facet, envelope, and result).
function execReportBundleFrom(fixture: SignedFixture): EventReproduction {
  const fillEvent: OrderEvent = {
    id: "evt-fill-1",
    order: "ord-repro-1",
    at: "2026-06-24T00:01:00Z",
    type: "fill",
    source: "api",
    signed: true,
    alg: "ed25519",
  };
  return {
    requestType: "execution_report",
    event: fillEvent,
    attestation: {
      signedEnvelope: fixture.envelope,
      keyId: fixture.keyId,
      alg: "ed25519",
      requestType: "execution_report",
      mode: "immediate",
      issuedAt: "2026-06-24T00:01:00Z",
      signed: true,
    },
    request: {
      requestType: "execution_report",
      orderId: "ord-repro-1",
      eventId: "evt-fill-1",
      instrument: "AAPL/USD",
      side: "buy",
      quantity: "10",
      amountKind: "quantity",
      orderType: "limit",
      limitPrice: "150.25",
      priceCurrency: "USD",
      accountId: "acc-1",
      verdict: "accept",
      result: {
        outcome: "applied",
        fillQuantity: "10",
        fillPrice: "150.25",
        fillLockPrice: "150.25",
        leavesQuantity: "0",
        orderStatus: "filled",
        blocks: [],
      },
    },
    response: {
      submitResponse: null,
      executionReport: {
        id: "evt-fill-1",
        blocks: [],
        outcomes: [],
        signedAttestation: fixture.envelope,
        attestationKeyId: fixture.keyId,
        signed: true,
      },
      confirm: null,
      cancel: null,
      reviewConfirm: null,
      reviewForce: null,
      reviewCancel: null,
    },
    canonicalApproval: fixture.canonical,
    publicKey: {
      keyId: fixture.keyId,
      alg: "ed25519",
      format: "pem-pkcs8",
      key: "PEM-PLACEHOLDER",
    },
    eSign: { alg: "ed25519", noESign: false, signed: true },
    signature: fixture.signature,
    reason: "",
  };
}

const fetchEventReproductionMock = vi.fn();
const fetchPublicKeyByIdMock = vi.fn();

function renderPanel(
  orderExternalId: string | null,
  eventId: string | null = "evt-repro-1",
  initialMode: "reproduction" | "verify" = "reproduction",
  auth?: { can: (id: string) => boolean },
) {
  return renderWithApi(
    <I18nextProvider i18n={i18n}>
      <OrderVerificationPanel
        orderExternalId={orderExternalId}
        eventId={eventId}
        initialMode={initialMode}
        open
        onOpenChange={() => {}}
      />
    </I18nextProvider>,
    {
      auth,
      api: {
        fetchEventReproduction: fetchEventReproductionMock,
        fetchPublicKeyById: fetchPublicKeyByIdMock,
      },
    },
  );
}

beforeEach(async () => {
  vi.clearAllMocks();
  await i18n.changeLanguage("en");
});

afterEach(() => {
  vi.useRealTimers();
});

// Find a readonly artifact textarea by its exact value (the LedgerBlock heading
// is the visual label, so artifacts are located by their verbatim content).
function textareaByValue(value: string): HTMLTextAreaElement | undefined {
  return screen
    .getAllByRole("textbox")
    .find((el) => (el as HTMLTextAreaElement).value === value) as
    | HTMLTextAreaElement
    | undefined;
}

describe("OrderVerificationPanel - reproduction mode", () => {
  it.each([
    ["review_confirm", "Confirm order review", "Review confirmation response"],
    ["review_cancel", "Cancel order review", "Review cancellation response"],
    ["review_force", "Force order review", "Forced review response"],
  ])(
    "renders %s request and its own response envelope",
    async (requestType, label, responseLabel) => {
      const fixture = await buildSignedEnvelope("review-key", { requestType });
      const facetFixture = await buildSignedEnvelope("facet-key", {
        requestType,
      });
      fetchPublicKeyByIdMock.mockResolvedValue({
        keyId: fixture.keyId,
        alg: "ed25519",
        format: "raw-base64",
        key: fixture.rawPublicKey,
      });
      const bundle = submitBundleFrom(fixture);
      bundle.requestType = requestType;
      bundle.attestation!.requestType = requestType;
      bundle.response = {
        submitResponse: null,
        executionReport: null,
        confirm: null,
        cancel: null,
        reviewConfirm:
          requestType === "review_confirm"
            ? {
                verdict: "accept",
                reasons: [],
                signedApproval: facetFixture.envelope,
                keyId: facetFixture.keyId,
                signed: true,
              }
            : null,
        reviewForce:
          requestType === "review_force"
            ? {
                verdict: "accept",
                reasons: [],
                signedApproval: facetFixture.envelope,
                keyId: facetFixture.keyId,
                signed: true,
              }
            : null,
        reviewCancel:
          requestType === "review_cancel"
            ? {
                order: {
                  id: "ord-repro-1",
                  account: "acc-1",
                  at: sampleEvent.at,
                  source: "api",
                  baseAsset: "AAPL",
                  quoteAsset: "USD",
                  side: "buy",
                  amountKind: "quantity",
                  amountValue: "10",
                  commissionSubtotals: [],
                  leavesQuantity: "0",
                  price: "150.25",
                  status: "cancelled",
                  displayPrice: "",
                  dropCopy: false,
                  signed: true,
                },
                signedAttestation: facetFixture.envelope,
                attestationKeyId: facetFixture.keyId,
                signed: true,
              }
            : null,
      };
      fetchEventReproductionMock.mockResolvedValue(bundle);
      renderPanel("ord-repro-1", "evt-repro-1");
      await screen.findByText(responseLabel);
      expect(screen.getAllByText(label).length).toBeGreaterThan(0);
      expect(textareaByValue(facetFixture.envelope)).toBeDefined();
    },
  );

  it("shows review marks beside the signed approval verdict", async () => {
    const fixture = await buildSignedEnvelope("review-key", {
      verdict: "review",
      reviews: [
        {
          code: "policy_reject",
          scope: "account",
          policy: "order_size",
          mode: "review_without_hold",
          reason: "Size needs review",
          details: "100 > 50",
        },
      ],
    });
    fetchPublicKeyByIdMock.mockResolvedValue({
      keyId: fixture.keyId,
      alg: "ed25519",
      format: "raw-base64",
      key: fixture.rawPublicKey,
    });
    fetchEventReproductionMock.mockResolvedValue(submitBundleFrom(fixture));
    renderPanel("ord-repro-1", "evt-repro-1");
    expect(await screen.findByText("Review mark 1")).toBeInTheDocument();
    expect(
      screen.getByText(/order_size · Review without hold/),
    ).toHaveTextContent("Size needs review · 100 > 50");
    expect(screen.getByText("Review")).toBeInTheDocument();
  });

  it("renders the envelope and canonical bytes verbatim for a submit event", async () => {
    const fixture = await buildSignedEnvelope("key-1");
    const bundle = submitBundleFrom(fixture);
    fetchEventReproductionMock.mockResolvedValue(bundle);
    fetchPublicKeyByIdMock.mockResolvedValue({
      keyId: "key-1",
      alg: "ed25519",
      format: "raw-base64",
      key: fixture.rawPublicKey,
    } satisfies PublicKeyMaterial);

    renderPanel("ord-repro-1", "evt-repro-1");

    await waitFor(() => expect(fetchEventReproductionMock).toHaveBeenCalled());
    // The endpoint is keyed on the (order, event) pair.
    const [orderId, eventId] = fetchEventReproductionMock.mock.calls[0];
    expect(orderId).toBe("ord-repro-1");
    expect(eventId).toBe("evt-repro-1");

    // The envelope textarea holds the exact server envelope, byte-for-byte.
    await screen.findByText("Envelope");
    expect(textareaByValue(fixture.envelope)).toBeDefined();

    // The canonical block holds the exact signed bytes.
    expect(
      screen.getByText("Canonical form (signed bytes)"),
    ).toBeInTheDocument();
    expect(textareaByValue(fixture.canonical)).toBeDefined();

    // The rotation-safe key id is shown prominently.
    expect(screen.getAllByText("key-1").length).toBeGreaterThan(0);

    // The request-type header names the localized request type (it also
    // reappears in the read-only breakdown row, so both occurrences are present).
    expect(screen.getAllByText("Submit").length).toBeGreaterThan(0);
  });

  it("renders an execution-report event's facet, verbatim envelope, and result", async () => {
    const fixture = await buildSignedEnvelope("key-er", {
      requestType: "execution_report",
    });
    const bundle = execReportBundleFrom(fixture);
    fetchEventReproductionMock.mockResolvedValue(bundle);
    fetchPublicKeyByIdMock.mockResolvedValue({
      keyId: "key-er",
      alg: "ed25519",
      format: "raw-base64",
      key: fixture.rawPublicKey,
    } satisfies PublicKeyMaterial);

    renderPanel("ord-repro-1", "evt-fill-1");

    // The execution-report response facet is shown, with its verbatim envelope.
    await screen.findByText("Execution-report response");
    expect(screen.getAllByText("Execution report").length).toBeGreaterThan(0);
    expect(textareaByValue(fixture.envelope)).toBeDefined();
    expect(textareaByValue(fixture.canonical)).toBeDefined();
  });

  it("verifies a valid signature against the attestation key id", async () => {
    const fixture = await buildSignedEnvelope("key-1");
    fetchEventReproductionMock.mockResolvedValue(submitBundleFrom(fixture));
    fetchPublicKeyByIdMock.mockResolvedValue({
      keyId: "key-1",
      alg: "ed25519",
      format: "raw-base64",
      key: fixture.rawPublicKey,
    } satisfies PublicKeyMaterial);

    const user = userEvent.setup();
    renderPanel("ord-repro-1", "evt-repro-1");

    await screen.findByText("Envelope");
    await user.click(screen.getByRole("button", { name: "Verify" }));

    await waitFor(() => expect(screen.getByText("VALID")).toBeInTheDocument());
    expect(fetchPublicKeyByIdMock).toHaveBeenCalledTimes(1);
    const [keyId, format] = fetchPublicKeyByIdMock.mock.calls[0];
    expect(keyId).toBe("key-1");
    expect(format).toBe("raw-base64");
  });

  it("keeps the event and shows a key lookup failure without retrying", async () => {
    const fixture = await buildSignedEnvelope("retired");
    fetchEventReproductionMock.mockResolvedValue(submitBundleFrom(fixture));
    fetchPublicKeyByIdMock.mockRejectedValue(new Error("Key unavailable"));

    renderPanel("ord-repro-1");
    await screen.findByText(/Verification could not run.*Key unavailable/);
    expect(textareaByValue(fixture.canonical)).toBeDefined();
    const verify = screen.getByRole("button", { name: "Verify" });
    expect(verify).toBeDisabled();
    await userEvent.setup().click(verify);
    expect(fetchPublicKeyByIdMock).toHaveBeenCalledTimes(1);
    expect(screen.queryByText("VALID")).not.toBeInTheDocument();
  });

  it("reports an invalid signature when the bytes do not match", async () => {
    const fixture = await buildSignedEnvelope("key-1");
    const bundle = submitBundleFrom(fixture);
    // Corrupt the signature so verification fails.
    bundle.signature = bytesToBase64Std(new Uint8Array(64));
    fetchEventReproductionMock.mockResolvedValue(bundle);
    fetchPublicKeyByIdMock.mockResolvedValue({
      keyId: "key-1",
      alg: "ed25519",
      format: "raw-base64",
      key: fixture.rawPublicKey,
    } satisfies PublicKeyMaterial);

    const user = userEvent.setup();
    renderPanel("ord-repro-1", "evt-repro-1");

    await screen.findByText("Envelope");
    await user.click(screen.getByRole("button", { name: "Verify" }));

    await waitFor(() =>
      expect(screen.getByText("INVALID")).toBeInTheDocument(),
    );
  });

  it("shows an unsigned state under eSign-off with no verify button", async () => {
    const fixture = await buildSignedEnvelope("", { alg: "none" });
    const bundle = submitBundleFrom(fixture);
    bundle.attestation = { ...bundle.attestation!, alg: "none", signed: false };
    bundle.eSign = { alg: "none", noESign: true, signed: false };
    bundle.signature = "";
    bundle.publicKey = null;
    fetchEventReproductionMock.mockResolvedValue(bundle);

    renderPanel("ord-repro-1", "evt-repro-1");

    // The envelope is still shown; no signature/public-key block, no verify button.
    await screen.findByText("Envelope");
    expect(screen.getAllByText("UNSIGNED").length).toBeGreaterThan(0);
    expect(
      screen.queryByRole("button", { name: "Verify" }),
    ).not.toBeInTheDocument();
    expect(fetchPublicKeyByIdMock).not.toHaveBeenCalled();
  });

  it("shows a decode failure alongside the persisted envelope", async () => {
    const bundle = submitBundleFrom(await buildSignedEnvelope("key-bad"));
    const reason = "persisted attestation envelope could not be decoded";
    fetchEventReproductionMock.mockResolvedValue({
      ...bundle,
      attestation: { ...bundle.attestation!, signedEnvelope: "corrupt" },
      request: null,
      response: null,
      canonicalApproval: null,
      publicKey: null,
      signature: "",
      reason,
    });

    renderPanel("ord-repro-1", "evt-repro-1");

    expect(await screen.findByRole("alert")).toHaveTextContent(reason);
    expect(screen.getByText("Envelope")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Verify" })).toBeNull();
    expect(fetchPublicKeyByIdMock).not.toHaveBeenCalled();
  });

  it("shows the reason and event body when there is no attestation", async () => {
    fetchEventReproductionMock.mockResolvedValue({
      requestType: "",
      event: sampleEvent,
      attestation: null,
      request: null,
      response: null,
      canonicalApproval: null,
      publicKey: null,
      eSign: { alg: "", noESign: false, signed: false },
      signature: "",
      reason: "event has no persisted attestation envelope",
    } satisfies EventReproduction);

    renderPanel("ord-repro-1", "evt-repro-1");

    expect(
      await screen.findByText("event has no persisted attestation envelope"),
    ).toBeInTheDocument();
    expect(screen.getByText("Event body")).toBeInTheDocument();
  });
});

describe("OrderVerificationPanel - verify envelope mode", () => {
  it("verifies a valid pasted envelope (happy path)", async () => {
    const fixture = await buildSignedEnvelope("key-paste");
    fetchPublicKeyByIdMock.mockResolvedValue({
      keyId: "key-paste",
      alg: "ed25519",
      format: "raw-base64",
      key: fixture.rawPublicKey,
    } satisfies PublicKeyMaterial);

    const user = userEvent.setup();
    renderPanel(null, null, "verify");

    const area = await screen.findByLabelText("Envelope", {
      selector: "textarea",
    });
    await user.click(area);
    await user.paste(fixture.envelope);
    await user.click(screen.getByRole("button", { name: "Verify" }));

    await waitFor(() => expect(screen.getByText("VALID")).toBeInTheDocument());
    expect(fetchPublicKeyByIdMock).toHaveBeenCalledWith(
      "key-paste",
      "raw-base64",
    );
    // The read-only breakdown appears with the parsed fields.
    expect(screen.getByText("Human-readable breakdown")).toBeInTheDocument();
    await user.clear(area);
    expect(screen.queryByText("VALID")).not.toBeInTheDocument();
    expect(
      screen.queryByText("Human-readable breakdown"),
    ).not.toBeInTheDocument();
  });

  it("verifies a pasted envelope with an unknown review mode and shows the raw mode", async () => {
    const fixture = await buildSignedEnvelope("key-unknown-review", {
      verdict: "review",
      reviews: [
        {
          code: "policy_reject",
          scope: "account",
          policy: "order_size",
          mode: "future_review_mode",
          reason: "Size needs review",
          details: "100 > 50",
        },
      ],
    });
    fetchPublicKeyByIdMock.mockResolvedValue({
      keyId: fixture.keyId,
      alg: "ed25519",
      format: "raw-base64",
      key: fixture.rawPublicKey,
    } satisfies PublicKeyMaterial);
    const user = userEvent.setup();
    renderPanel(null, null, "verify");
    const area = await screen.findByLabelText("Envelope", {
      selector: "textarea",
    });
    await user.click(area);
    await user.paste(fixture.envelope);
    await user.click(screen.getByRole("button", { name: "Verify" }));

    expect(await screen.findByText("VALID")).toBeInTheDocument();
    expect(fetchPublicKeyByIdMock).toHaveBeenCalledWith(
      fixture.keyId,
      "raw-base64",
    );
    expect(screen.getByText("Review mark 1")).toBeInTheDocument();
    expect(
      screen.getByText(/order_size · future_review_mode/),
    ).toHaveTextContent("Size needs review · 100 > 50");
    expect(
      screen.queryByText(/ruleMode\.future_review_mode/),
    ).not.toBeInTheDocument();
  });

  it("parses a generalized execution-report payload with its result section", async () => {
    const fixture = await buildSignedEnvelope("key-gen", {
      approvalId: "approval-exec-1",
      approvalRef: "approval-submit-1",
      requestType: "execution_report",
      mode: "hold",
      eventId: "evt-fill-1",
      venue: "XNAS",
      priceCurrency: "USD",
      timeInForce: "gtc",
      accountGroupId: "equity-desks",
      nonce: "nonce-exec-1",
      rejectCode: "pnl_kill_switch_triggered",
      rejectScope: "account",
      rejectPolicy: "daily_loss",
      rejectReason: "Daily loss threshold reached",
      principal: "operator@example.test",
      executionReport: {
        baseAsset: "AAPL",
        quoteAsset: "USD",
        fillQuantity: "10",
        fillPrice: "150.25",
        leavesQuantity: "0",
        lockPrice: "149.75",
        lock: "opaque-lock",
        commission: { amount: "-0.25", currency: "USD" },
        order: "ord-repro-1",
        account: "desk-alpha",
        side: "buy",
        orderStatus: "filled",
        force: false,
      },
      result: {
        outcome: "applied",
        fillQuantity: "10",
        fillPrice: "150.25",
        fillLockPrice: "149.75",
        commission: { amount: "-0.30", currency: "USD" },
        leavesQuantity: "0",
        orderStatus: "filled",
        blocks: [
          {
            account: "desk-alpha",
            code: "pnl_kill_switch_triggered",
            reason: "Daily loss threshold reached",
            details: "limit=-1000",
          },
        ],
      },
    });
    fetchPublicKeyByIdMock.mockResolvedValue({
      keyId: "key-gen",
      alg: "ed25519",
      format: "raw-base64",
      key: fixture.rawPublicKey,
    } satisfies PublicKeyMaterial);

    const user = userEvent.setup();
    renderPanel(null, null, "verify");

    const area = await screen.findByLabelText("Envelope", {
      selector: "textarea",
    });
    await user.click(area);
    await user.paste(fixture.envelope);
    await user.click(screen.getByRole("button", { name: "Verify" }));

    await waitFor(() => expect(screen.getByText("VALID")).toBeInTheDocument());
    // The result section is surfaced in the breakdown for a non-submit payload.
    expect(screen.getAllByText("Order status")).toHaveLength(2);
    expect(screen.getByText("Execution-report request")).toBeInTheDocument();
    expect(screen.getByText("Version")).toBeInTheDocument();
    expect(screen.getByText("approval-exec-1")).toBeInTheDocument();
    expect(screen.getByText("approval-submit-1")).toBeInTheDocument();
    expect(screen.getAllByText("ord-repro-1").length).toBeGreaterThan(0);
    expect(screen.getByText("evt-fill-1")).toBeInTheDocument();
    expect(screen.getByText("XNAS")).toBeInTheDocument();
    // Code fields show their catalog labels; the engine policy name is an
    // identifier and stays as recorded.
    expect(screen.getByText("Execution report")).toBeInTheDocument();
    expect(screen.getByText("Submit and wait")).toBeInTheDocument();
    expect(screen.getByText("GTC - Good till cancelled")).toBeInTheDocument();
    expect(screen.getByText("equity-desks")).toBeInTheDocument();
    expect(screen.getByText("Limit")).toBeInTheDocument();
    expect(screen.getByText("nonce-exec-1")).toBeInTheDocument();
    expect(screen.getByText("P&L kill switch triggered")).toBeInTheDocument();
    expect(screen.getByText("account")).toBeInTheDocument();
    expect(screen.getByText("daily_loss")).toBeInTheDocument();
    expect(screen.getAllByText("Buy")).toHaveLength(2);
    expect(screen.getAllByText("Filled")).toHaveLength(2);
    expect(screen.getByText("no")).toBeInTheDocument();
    expect(screen.getByText("Applied")).toBeInTheDocument();
    expect(
      screen.getAllByText("Daily loss threshold reached").length,
    ).toBeGreaterThan(0);
    expect(screen.getByText("operator@example.test")).toBeInTheDocument();
    // Even a legacy or hostile envelope carrying a lock field must not surface it.
    expect(screen.queryByText("opaque-lock")).not.toBeInTheDocument();
    expect(screen.getByText("-0.25 USD")).toBeInTheDocument();
    expect(screen.getByText("Recorded result")).toBeInTheDocument();
    expect(screen.getByText("Fill lock price")).toBeInTheDocument();
    expect(screen.getByText("-0.30 USD")).toBeInTheDocument();
    expect(screen.getByText("Block 1")).toBeInTheDocument();
    expect(
      screen.getByText(
        "desk-alpha · P&L kill switch triggered · Daily loss threshold reached · limit=-1000",
      ),
    ).toBeInTheDocument();
  });

  it("surfaces an unknown key id (404) as an inline error", async () => {
    const fixture = await buildSignedEnvelope("key-gone");
    fetchPublicKeyByIdMock.mockRejectedValue(
      new ApiError("not found", "not_found", 404),
    );

    const user = userEvent.setup();
    renderPanel(null, null, "verify");

    const area = await screen.findByLabelText("Envelope", {
      selector: "textarea",
    });
    await user.click(area);
    await user.paste(fixture.envelope);
    await user.click(screen.getByRole("button", { name: "Verify" }));

    await waitFor(() =>
      expect(
        screen.getByText(/No public key is known for key id key-gone/),
      ).toBeInTheDocument(),
    );
  });

  it("rejects a malformed envelope with an inline error", async () => {
    const user = userEvent.setup();
    renderPanel(null, null, "verify");

    const area = await screen.findByLabelText("Envelope", {
      selector: "textarea",
    });
    await user.click(area);
    await user.paste("not-a-real-envelope");
    await user.click(screen.getByRole("button", { name: "Verify" }));

    await waitFor(() => expect(screen.getByText("ERROR")).toBeInTheDocument());
    expect(fetchPublicKeyByIdMock).not.toHaveBeenCalled();
  });

  it("rejects inconsistent signing identities before looking up a key", async () => {
    const fixture = await buildSignedEnvelope("outer", { keyId: "inner" });
    const user = userEvent.setup();
    renderPanel(null, null, "verify");
    const area = await screen.findByLabelText("Envelope", {
      selector: "textarea",
    });
    await user.click(area);
    await user.paste(fixture.envelope);
    await user.click(screen.getByRole("button", { name: "Verify" }));
    expect(await screen.findByText("ERROR")).toBeInTheDocument();
    expect(fetchPublicKeyByIdMock).not.toHaveBeenCalled();
  });

  it("treats an alg-none envelope as unsigned without fetching a key", async () => {
    const fixture = await buildSignedEnvelope("", { alg: "none", keyId: "" });
    const user = userEvent.setup();
    renderPanel(null, null, "verify");

    const area = await screen.findByLabelText("Envelope", {
      selector: "textarea",
    });
    await user.click(area);
    await user.paste(fixture.envelope);
    await user.click(screen.getByRole("button", { name: "Verify" }));

    await waitFor(() =>
      expect(screen.getByText("UNSIGNED")).toBeInTheDocument(),
    );
    expect(fetchPublicKeyByIdMock).not.toHaveBeenCalled();
  });

  it("opens directly in verify mode with no reproduction tab", () => {
    renderPanel(null, null, "verify");
    expect(
      screen.queryByRole("tab", { name: "Reproduction" }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("tab", { name: "Verify envelope" }),
    ).toBeInTheDocument();
  });
});

// An execution-report reproduction whose approval names the account wherever
// the payload can: the request, its group, the report and a recorded block.
async function renderReproductionNaming(account: string) {
  const block = {
    account,
    policy: "daily_loss",
    code: "pnl_kill_switch_triggered",
    reason: "Daily loss limit",
    details: "limit=-1000",
  };
  const result = {
    outcome: "applied",
    fillQuantity: "10",
    fillPrice: "150.25",
    fillLockPrice: "150.25",
    leavesQuantity: "0",
    orderStatus: "filled",
    blocks: [block],
  };
  const fixture = await buildSignedEnvelope("key-account", {
    requestType: "execution_report",
    accountId: account,
    accountGroupId: "equity-desks",
    executionReport: {
      baseAsset: "AAPL",
      quoteAsset: "USD",
      fillQuantity: "10",
      fillPrice: "150.25",
      leavesQuantity: "0",
      order: "ord-repro-1",
      account,
      side: "buy",
      orderStatus: "filled",
      force: false,
    },
    result,
  });
  const bundle = execReportBundleFrom(fixture);
  bundle.request = { ...bundle.request!, accountId: account, result };
  bundle.response!.executionReport!.blocks = [block];
  fetchEventReproductionMock.mockResolvedValue(bundle);
  fetchPublicKeyByIdMock.mockResolvedValue({
    keyId: "key-account",
    alg: "ed25519",
    format: "raw-base64",
    key: fixture.rawPublicKey,
  } satisfies PublicKeyMaterial);

  renderPanel("ord-repro-1", "evt-fill-1");
  await screen.findByText("Human-readable breakdown");
  return { fixture, bundle };
}

describe("OrderVerificationPanel - accounts", () => {
  it("names the account in the breakdown while accounts are shown", async () => {
    await renderReproductionNaming("desk-alpha");

    expect(screen.getAllByText("Account")).toHaveLength(2);
    expect(screen.getByText("Account group")).toBeInTheDocument();
    expect(screen.getAllByText("desk-alpha")).toHaveLength(2);
    expect(screen.getByText("equity-desks")).toBeInTheDocument();
    expect(
      screen.getByText(
        "desk-alpha · P&L kill switch triggered · Daily loss limit · limit=-1000",
      ),
    ).toBeInTheDocument();
  });

  it("keeps the account out of the breakdown but not out of the signed artifacts while accounts are hidden", async () => {
    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: false,
    });
    const { fixture, bundle } = await renderReproductionNaming("main");

    expect(screen.queryByText("Account")).not.toBeInTheDocument();
    expect(screen.queryByText("Account group")).not.toBeInTheDocument();
    expect(screen.queryByText("main")).not.toBeInTheDocument();
    expect(screen.queryByText("equity-desks")).not.toBeInTheDocument();
    expect(screen.getByText("Block 1")).toBeInTheDocument();
    expect(
      screen.getByText(
        "P&L kill switch triggered · Daily loss limit · limit=-1000",
      ),
    ).toBeInTheDocument();

    expect(fixture.canonical).toContain('"accountId":"main"');
    expect(textareaByValue(fixture.envelope)).toBeDefined();
    expect(textareaByValue(fixture.canonical)).toBeDefined();
    expect(
      textareaByValue(JSON.stringify(bundle.request, null, 2)),
    ).toBeDefined();
  });
});

describe("OrderVerificationPanel - mode switching", () => {
  it("switches from reproduction to verify envelope", async () => {
    const fixture = await buildSignedEnvelope("key-1");
    fetchEventReproductionMock.mockResolvedValue(submitBundleFrom(fixture));

    const user = userEvent.setup();
    renderPanel("ord-repro-1", "evt-repro-1");

    await screen.findByText("Envelope");
    await user.click(screen.getByRole("tab", { name: "Verify envelope" }));

    // The paste textarea placeholder confirms the verify-envelope pane is active.
    expect(
      screen.getByPlaceholderText("Paste a base64url envelope…"),
    ).toBeInTheDocument();
  });
});

describe("OrderVerificationPanel - split rights", () => {
  it("does not load the reproduction when orders.events.reproduction.get is denied and keeps the verify tab", () => {
    renderPanel("ord-repro-1", "evt-repro-1", "reproduction", {
      can: (id) => id !== "orders.events.reproduction.get",
    });

    expect(
      screen.getByPlaceholderText("Paste a base64url envelope…"),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("tab", { name: "Reproduction" }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("tab", { name: "Verify envelope" }),
    ).toBeInTheDocument();
    expect(fetchEventReproductionMock).not.toHaveBeenCalled();
  });

  it("reads no public key and offers no verification when signing.keys.public.get is denied", async () => {
    const fixture = await buildSignedEnvelope("key-1");
    fetchEventReproductionMock.mockResolvedValue(submitBundleFrom(fixture));
    fetchPublicKeyByIdMock.mockResolvedValue({
      keyId: "key-1",
      alg: "ed25519",
      format: "raw-base64",
      key: fixture.rawPublicKey,
    } satisfies PublicKeyMaterial);
    renderPanel("ord-repro-1", "evt-repro-1", "reproduction", {
      can: (id) => id !== "signing.keys.public.get",
    });

    await screen.findByText("Envelope");

    expect(
      screen.queryByRole("tab", { name: "Verify envelope" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Verify" }),
    ).not.toBeInTheDocument();
    expect(fetchPublicKeyByIdMock).not.toHaveBeenCalled();
  });
});
