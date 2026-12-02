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

package httpapi

import (
	"context"
	"net/http"

	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
)

// PublicSigningKeys supplies the public keys clients need to verify envelopes,
// including envelopes issued before rotation.
type PublicSigningKeys interface {
	ActivePublicKey(ctx context.Context, format string) (string, error)
	PublicKeyByID(ctx context.Context, keyID, format string) (string, error)
}

// ApprovalSubmitter evaluates and records an order and returns its approval.
type ApprovalSubmitter interface {
	AccountFeatures() backend.AccountFeatures
	SubmitOrder(context.Context, domain.Order, string, domain.MissingAccountPolicy) (backend.SignedApproval, error)
}

// RegisterApprovalSubmitRoute exposes the order submission endpoint to hosts
// that supply their own authentication and authorization.
func RegisterApprovalSubmitRoute(registry *httpx.RouteRegistry, svc ApprovalSubmitter) {
	register(registry, "orders.submit.post", http.MethodPost, "/orders/submit", handleSubmitOrder(svc))
}

// RegisterPublicSigningKeyRoutes registers the two public-key reads. The
// embedding host supplies authentication and authorization for both routes.
func RegisterPublicSigningKeyRoutes(registry *httpx.RouteRegistry, svc PublicSigningKeys) {
	registerDuringSetup(registry, "signing.keys.active-public.get", http.MethodGet, "/signing/keys/active/public", handleGetActivePublicKey(svc))
	registerDuringSetup(registry, "signing.keys.public.get", http.MethodGet, "/signing/keys/{keyId}/public", handleGetSigningKeyPublic(svc))
}

func handleGenerateSigningKey(svc backend.ControlPlane) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, err := svc.GenerateSigningKey(r.Context())
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, map[string]any{"key": toSigningKeyDTO(key)})
	}
}

// handleImportSigningKey handles POST /api/v1/signing/keys/import. The body
// carries the raw key material and the format (pem-pkcs8 | openssh | raw-base64).
func handleImportSigningKey(svc backend.ControlPlane) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req signingKeyImportRequestDTO
		if !httpx.DecodeBody(w, r, &req) {
			return
		}
		if req.Key == "" {
			httpx.WriteValidationProblem(w, "key material is required", "/key", "required")
			return
		}
		if req.Format == "" {
			httpx.WriteValidationProblem(w, "format is required", "/format", "required")
			return
		}
		key, err := svc.ImportSigningKey(r.Context(), req.Key, req.Format)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, map[string]any{"key": toSigningKeyDTO(key)})
	}
}

// handleListSigningKeys handles GET /api/v1/signing/keys. It returns all keys
// including inactive ones (connectors need public keys to verify signatures on
// in-flight envelopes). Private material is never returned.
func handleListSigningKeys(svc backend.ControlPlane) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		keys, err := svc.ListSigningKeys(r.Context())
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		dtos := make([]signingKeyDTO, 0, len(keys))
		for _, k := range keys {
			dtos = append(dtos, toSigningKeyDTO(k))
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"keys": dtos})
	}
}

// handleGetActivePublicKey handles GET /api/v1/signing/keys/active/public. The
// optional ?format= parameter selects the export format
// (pem-pkcs8 | openssh | raw-base64); the default is pem-pkcs8.
func handleGetActivePublicKey(svc PublicSigningKeys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		format := signingKeyFormatOrDefault(r)
		if !validSigningKeyFormat(format) {
			httpx.WriteValidationProblem(
				w, "format must be pem-pkcs8, openssh, or raw-base64", "/format", "enum",
			)
			return
		}
		pub, err := svc.ActivePublicKey(r.Context(), format)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, publicKeyDTO{PublicKey: pub})
	}
}

// handleGetSigningKeyPublic handles GET /api/v1/signing/keys/{keyId}/public. It
// resolves the public key by id (rotation-safe: not the active key), so the
// reproduction panel's paste-to-verify can resolve the keyId embedded in any
// pasted envelope, including one signed under a since-rotated key. The optional
// ?format= parameter selects the export format (pem-pkcs8 | openssh |
// raw-base64); the default is pem-pkcs8. Only public material is ever returned;
// an unknown id is a 404.
func handleGetSigningKeyPublic(svc PublicSigningKeys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		keyID, err := httpx.PathSigningKeyID(r)
		if err != nil {
			httpx.WriteBadRequestProblem(w, err.Error(), "url_encoding")
			return
		}
		format := signingKeyFormatOrDefault(r)
		if !validSigningKeyFormat(format) {
			httpx.WriteValidationProblem(
				w, "format must be pem-pkcs8, openssh, or raw-base64", "/format", "enum",
			)
			return
		}
		pub, err := svc.PublicKeyByID(r.Context(), keyID, format)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, publicKeyMaterialDTO{
			KeyID:  keyID,
			Alg:    "ed25519",
			Format: format,
			Key:    pub,
		})
	}
}

// signingKeyFormatOrDefault reads the ?format= query parameter, defaulting to
// pem-pkcs8 when absent.
func signingKeyFormatOrDefault(r *http.Request) string {
	format := r.URL.Query().Get("format")
	if format == "" {
		return "pem-pkcs8"
	}
	return format
}

// validSigningKeyFormat reports whether format is a supported public-key export
// format.
func validSigningKeyFormat(format string) bool {
	switch format {
	case "pem-pkcs8", "openssh", "raw-base64":
		return true
	default:
		return false
	}
}

// handleGetSigningConfig handles GET /api/v1/signing/config. It returns the
// current signing configuration (the global eSign-off flag).
func handleGetSigningConfig(svc backend.ControlPlane) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		noESign, err := svc.GetNoESign(r.Context())
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, signingConfigDTO{NoESign: noESign})
	}
}

// handleSetSigningConfig handles PUT /api/v1/signing/config. The body carries
// the new eSign-off state.
func handleSetSigningConfig(svc backend.ControlPlane) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req signingConfigUpdateDTO
		if !httpx.DecodeBody(w, r, &req) {
			return
		}
		if req.NoESign == nil {
			httpx.WriteValidationProblem(w, "noESign is required", "/noESign", "required")
			return
		}
		if err := svc.SetNoESign(r.Context(), *req.NoESign); err != nil {
			httpx.WriteErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, signingConfigDTO{NoESign: *req.NoESign})
	}
}

// --- order approval ---------------------------------------------------------

// handleSubmitOrder handles
// POST /api/v1/orders/submit?missingAccount=create|reject. The body carries
// the order fields, an optional caller-supplied external id, and the submit mode
// (hold | immediate). The hold wire value is retained for compatibility and
// selects the workflow path that waits for execution reports. Submit CREATES
// the order exactly once: it runs pre-trade in the given mode and records the
// order, then issues an approval envelope on accept. The returned id is the one
// actually used (the supplied one when valid, else a generated one), so
// confirm/cancel resolve the same order. There is no separate persisting create before submit.
func handleSubmitOrder(svc ApprovalSubmitter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req submitOrderRequestDTO
		if !httpx.DecodeBody(w, r, &req) {
			return
		}
		mode := req.Mode
		if mode == "" {
			httpx.WriteValidationProblem(w, "mode is required", "/mode", "required")
			return
		}
		if mode != backend.SubmitModeHold && mode != backend.SubmitModeImmediate {
			httpx.WriteValidationProblem(
				w, "mode must be hold or immediate", "/mode", "enum",
			)
			return
		}
		order, err := submitOrderFromDTO(req.orderFields(), svc.AccountFeatures())
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		missing, err := missingAccountQuery(r, order.Account)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		approval, err := svc.SubmitOrder(r.Context(), order, mode, missing)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, signedApprovalDTO{
			AlertFailure:    httpx.ToAlertFailureDTO(approval.AlertFailure),
			SignedApproval:  approval.SignedApproval,
			KeyID:           approval.KeyID,
			OrderExternalID: approval.OrderExternalID,
			Verdict:         string(approval.Verdict),
			Reasons:         httpx.ToOrderRejectDTOs(approval.Reasons),
			Reviews:         httpx.ToReviewMarkDTOs(approval.Reviews),
		})
	}
}

// handleSubmitDropCopyOrder handles the distinct unsigned drop-copy submit at
// POST /api/v1/orders/drop-copy/submit?missingAccount=create. Its external id is
// optional; when omitted, the store assigns one. Duplicate ids follow the
// ordinary unique-store conflict path; no approval envelope is produced. Only
// missingAccount=create is accepted here (see the backend).
func handleSubmitDropCopyOrder(svc backend.ControlPlane) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req submitDropCopyOrderRequestDTO
		if !httpx.DecodeBody(w, r, &req) {
			return
		}
		order, err := submitOrderFromDTO(req.orderFields(), svc.AccountFeatures())
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		missing, err := missingAccountQuery(r, order.Account)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		created, err := svc.SubmitDropCopyOrder(r.Context(), order, missing)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, dropCopyOrderResponseDTO{
			OrderExternalID: created.ExternalID.String(),
			Status:          string(created.Status),
		})
	}
}

func submitOrderFromDTO(
	req submitOrderFieldsDTO, features backend.AccountFeatures,
) (domain.Order, error) {
	order := domain.Order{
		Account:     domain.AccountID(req.Account),
		BaseAsset:   req.BaseAsset,
		QuoteAsset:  req.QuoteAsset,
		Side:        domain.OrderSide(req.Side),
		AmountKind:  domain.OrderAmountKind(req.AmountKind),
		AmountValue: req.AmountValue,
		Price:       req.Price,
	}
	// The backend seam validates the id too, for callers that never pass here.
	// The surface repeats it so a malformed account is reported ahead of the
	// secondary missingAccount parameter error. When the composition does not
	// offer accounts, an omitted account reaches the backend, whose account
	// scope supplies the one account.
	if order.Account != "" || features.Accounts() {
		if err := domain.ValidateAccountID(order.Account); err != nil {
			return domain.Order{}, err
		}
	}
	if req.ID == "" {
		return order, nil
	}
	id, err := domain.ParseExternalID(req.ID)
	if err != nil {
		return domain.Order{}, err
	}
	order.ExternalID = id
	return order, nil
}

// handleConfirmExecution handles POST /api/v1/orders/{id}/confirm. Officer
// authorizes the shortcut from the signed hold-mode approval recorded at submit.
func handleConfirmExecution(svc backend.ControlPlane) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		orderID, err := httpx.PathOrderExternalID(r)
		if err != nil {
			httpx.WriteBadRequestProblem(w, err.Error(), "url_encoding")
			return
		}
		order, att, err := svc.ConfirmExecution(r.Context(), orderID)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		presentation := orderPresentationByID(
			r.Context(), svc, order.ExternalID,
		)
		httpx.WriteJSON(w, http.StatusOK, orderMutationResponseDTO{
			Order: httpx.ToOrderDTO(
				order, presentation.displayPrice, presentation.signed,
			),
			SignedAttestation: att.SignedAttestation,
			AttestationKeyID:  att.KeyID,
			Signed:            att.Signed,
		})
	}
}

// handleCancelOrder handles POST /api/v1/orders/{id}/cancel. The body carries
// optional caller-reported leaves and an optional reason. Officer authorizes the
// shortcut from the signed hold-mode approval recorded at submit.
func handleCancelOrder(svc backend.ControlPlane) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		orderID, err := httpx.PathOrderExternalID(r)
		if err != nil {
			httpx.WriteBadRequestProblem(w, err.Error(), "url_encoding")
			return
		}
		var req cancelOrderRequestDTO
		if !httpx.DecodeBody(w, r, &req) {
			return
		}
		order, att, err := svc.CancelOrder(
			r.Context(), orderID, req.LeavesQuantity, req.Reason)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		presentation := orderPresentationByID(
			r.Context(), svc, order.ExternalID,
		)
		httpx.WriteJSON(w, http.StatusOK, orderMutationResponseDTO{
			Order: httpx.ToOrderDTO(
				order, presentation.displayPrice, presentation.signed,
			),
			SignedAttestation: att.SignedAttestation,
			AttestationKeyID:  att.KeyID,
			Signed:            att.Signed,
		})
	}
}

// handleDecideOrderReview handles POST /api/v1/orders/{id}/review/confirm and
// POST /api/v1/orders/{id}/review/force. The decide function is the backend's
// confirm or force decision. It writes the shared decision response: the order,
// its signed decision, and venueSend for an accepted trading order.
func handleDecideOrderReview(
	svc backend.ControlPlane,
	decide func(context.Context, string) (domain.Order, backend.VenueSendResult, error),
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		orderID, err := httpx.PathOrderExternalID(r)
		if err != nil {
			httpx.WriteBadRequestProblem(w, err.Error(), "url_encoding")
			return
		}
		order, result, err := decide(r.Context(), orderID)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		send, err := toVenueSendDTO(result.Send)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		presentation := orderPresentationByID(r.Context(), svc, order.ExternalID)
		approval := result.Approval
		reasons := append([]httpx.OrderRejectDTO{}, httpx.ToOrderRejectDTOs(approval.Reasons)...)
		httpx.WriteJSON(w, http.StatusOK, confirmOrderReviewResponseDTO{
			AlertFailure: httpx.ToAlertFailureDTO(approval.AlertFailure),
			Order:        httpx.ToOrderDTO(order, presentation.displayPrice, presentation.signed),
			Decision: reviewDecisionDTO{
				Verdict: string(approval.Verdict), Reasons: reasons,
				SignedApproval: approval.SignedApproval, KeyID: approval.KeyID, Signed: approval.Signed,
			},
			VenueSend: send,
		})
	}
}

func handleCancelOrderReview(svc backend.ControlPlane) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		orderID, err := httpx.PathOrderExternalID(r)
		if err != nil {
			httpx.WriteBadRequestProblem(w, err.Error(), "url_encoding")
			return
		}
		order, att, alertFailure, err := svc.CancelOrderReview(r.Context(), orderID)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		presentation := orderPresentationByID(r.Context(), svc, order.ExternalID)
		httpx.WriteJSON(w, http.StatusOK, orderMutationResponseDTO{
			AlertFailure:      httpx.ToAlertFailureDTO(alertFailure),
			Order:             httpx.ToOrderDTO(order, presentation.displayPrice, presentation.signed),
			SignedAttestation: att.SignedAttestation, AttestationKeyID: att.KeyID, Signed: att.Signed,
		})
	}
}

// --- dashboard / service ----------------------------------------------------

// handleOverview handles GET /api/v1/overview. The optional ?since= query
// parameter (RFC3339) sets the "today" boundary for the orders-today tally;
// when absent or unparseable it falls back to the server-local start of day.
