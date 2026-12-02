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

package backend

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/node"
	fwsigning "go.openpit.dev/officer/framework/signing"
	"go.openpit.dev/officer/framework/store"
)

// Submit modes for a signed approval. SubmitModeImmediate commits and settles
// at the order's own price and refuses an order without one; SubmitModeHold is
// the workflow submit, whose later state changes arrive as execution reports.
const (
	SubmitModeImmediate = domain.SubmitModeImmediate
	SubmitModeHold      = domain.SubmitModeHold
)

// approvalPayloadVersion is the canonical payload schema version.
const approvalPayloadVersion = 1

// AlertFailure is an alert step that failed after the order was committed.
// The order operation itself succeeded.
type AlertFailure struct {
	Step    string
	Message string
}

// SignedApproval is the backend-facing result of issuing a signed approval. The
// surface layers map it onto their wire DTO. SignedApproval is the
// base64url-encoded signed (or eSign-off) envelope; KeyID is the signing key id
// (empty under eSign-off); Signed reports whether the envelope carries a
// signature.
type SignedApproval struct {
	// SignedApproval is the base64url-encoded approval envelope.
	SignedApproval string
	// KeyID is the signing key id; empty under eSign-off.
	KeyID string
	// OrderExternalID is the opaque public handle of the recorded order the approval
	// authorises. It is the order's external id, never a surrogate or engine id.
	OrderExternalID string
	// Verdict is the pre-trade decision carried by the signed envelope.
	Verdict domain.Verdict
	// Reasons carries the engine reject reasons when Verdict is "reject".
	Reasons []domain.OrderReject
	// Reviews is non-empty only for review; populated by the review flow.
	Reviews []domain.ReviewMark
	// Signed reports whether the envelope carries an Ed25519 signature.
	Signed bool
	// AlertFailure is nil when the committed order's alert step succeeded.
	AlertFailure *AlertFailure
}

func finishOrderReviewNotifications(operationErr, notificationErr error) (*AlertFailure, error) {
	if notificationErr == nil {
		return nil, operationErr
	}
	if operationErr != nil {
		return nil, errors.Join(operationErr, notificationErr)
	}
	children := []error{notificationErr}
	if joined, ok := notificationErr.(interface{ Unwrap() []error }); ok {
		children = joined.Unwrap()
	}
	var failure *domain.OrderReviewAlertError
	var otherErrors []error
	for _, child := range children {
		if alertErr, ok := child.(*domain.OrderReviewAlertError); ok {
			if failure != nil {
				return nil, errors.Join(notificationErr,
					fmt.Errorf("backend: multiple order review alert failures in one operation"))
			}
			failure = alertErr
		} else if child != nil {
			otherErrors = append(otherErrors, child)
		}
	}
	var other error
	switch len(otherErrors) {
	case 0:
	case 1:
		other = otherErrors[0]
	default:
		other = errors.Join(otherErrors...)
	}
	if failure != nil {
		return &AlertFailure{Step: failure.Step, Message: failure.Cause.Error()}, other
	}
	return nil, other
}

type eventPayloadBuilder func(domain.OrderEvent) (domain.ApprovalPayload, bool, error)

type signedEventCapture func(Attestation, domain.ApprovalPayload)

type decisionPayloadInputs struct {
	mode                string
	approvalID          string
	approvalRef         string
	verdict             domain.Verdict
	rejects             []domain.OrderReject
	reviews             []domain.ReviewMark
	settlementLockPrice string
	persistence         *engine.ExecutionReportPersistence
}

// captureDecisionEvent returns a capture that saves the verdict's attestation
// and payload, excluding lifecycle and settlement events.
func captureDecisionEvent(
	issued *Attestation, payload *domain.ApprovalPayload,
) signedEventCapture {
	return func(att Attestation, p domain.ApprovalPayload) {
		if p.Result == nil && p.Verdict != "" {
			*issued = att
			*payload = p
		}
	}
}

// signerOrErr returns the configured signer or an unconfigured error. The
// signing and approval surfaces require a signer; nil or unavailable signing
// means the feature was not wired.
func (s *Service) signerOrErr() (fwsigning.Service, error) {
	if fwsigning.IsUnavailable(s.signer) {
		return nil, fwsigning.ErrNotConfigured
	}
	return s.signer, nil
}

func missingAttestationError(requestType domain.AttestationRequestType) error {
	return fmt.Errorf("backend: %s attestation missing", requestType)
}

func persistedEventAttestation(
	ctx context.Context,
	n node.Node,
	order domain.ExternalID,
	eventType domain.OrderEventType,
) (Attestation, bool, error) {
	detail, err := n.GetOrder(ctx, order)
	if err != nil {
		return Attestation{}, false, err
	}
	for i := len(detail.Events) - 1; i >= 0; i-- {
		event := detail.Events[i]
		if event.Order != order || event.Type != eventType {
			continue
		}
		if event.Attestation == nil || event.Attestation.SignedEnvelope == "" {
			continue
		}
		return Attestation{
			SignedAttestation: event.Attestation.SignedEnvelope,
			KeyID:             event.Attestation.KeyID,
			EventExternalID:   event.ExternalID.String(),
			Signed:            event.Attestation.Alg != fwsigning.AlgNone,
		}, true, nil
	}
	return Attestation{}, false, nil
}

func recordedSubmitMode(detail domain.OrderDetail) (string, error) {
	for _, event := range detail.Events {
		attestation := event.Attestation
		if attestation == nil || attestation.RequestType != domain.AttestationRequestSubmit {
			continue
		}
		switch attestation.Mode {
		case SubmitModeHold, SubmitModeImmediate:
			return attestation.Mode, nil
		default:
			return "", fmt.Errorf("backend: invalid submit attestation mode %q", attestation.Mode)
		}
	}
	return "", missingAttestationError(domain.AttestationRequestSubmit)
}

func signingMode(
	ctx context.Context, signer fwsigning.Service,
) (bool, string, error) {
	off, err := signer.NoESign(ctx)
	if err != nil {
		return false, "", err
	}
	if off {
		return true, "", nil
	}
	keys, err := signer.ListKeys(ctx)
	if err != nil {
		return false, "", err
	}
	keyID := activeKeyID(keys)
	if keyID == "" {
		return false, "", fmt.Errorf("signing: no active key: %w", domain.ErrNotFound)
	}
	return false, keyID, nil
}

func eventAttestor(
	signer fwsigning.Service,
	off bool,
	keyID string,
	requestType domain.AttestationRequestType,
	build eventPayloadBuilder,
	capture signedEventCapture,
) store.EventAttestor {
	return func(
		ctx context.Context, event domain.OrderEvent,
	) (domain.EventAttestation, bool, error) {
		payload, ok, err := build(event)
		if err != nil || !ok {
			return domain.EventAttestation{}, false, err
		}
		actualRequestType := requestType
		if payload.RequestType != "" {
			actualRequestType = domain.AttestationRequestType(payload.RequestType)
		}
		payload.RequestType = string(actualRequestType)
		payload.EventExternalID = event.ExternalID.String()
		var envelope string
		signed := false
		if off {
			payload.KeyID = ""
			payload.Alg = fwsigning.AlgNone
			envelope, err = signer.SignNone(ctx, payload)
		} else {
			payload.KeyID = keyID
			payload.Alg = fwsigning.AlgEd25519
			envelope, err = signer.Sign(ctx, payload)
			signed = true
		}
		if err != nil {
			return domain.EventAttestation{}, false, err
		}
		att := domain.EventAttestation{
			SignedEnvelope: envelope,
			KeyID:          payload.KeyID,
			Alg:            payload.Alg,
			RequestType:    requestType,
			Mode:           payload.Mode,
			IssuedAt:       payload.IssuedAt,
		}
		if capture != nil {
			capture(Attestation{
				SignedAttestation: envelope,
				KeyID:             payload.KeyID,
				EventExternalID:   event.ExternalID.String(),
				Signed:            signed,
			}, payload)
		}
		att.RequestType = actualRequestType
		return att, true, nil
	}
}

// --- Signing keys -----------------------------------------------------------

// GenerateSigningKey generates a fresh Ed25519 keypair, makes it the sole active
// key, audits the action, and returns it without the private half.
func (s *Service) GenerateSigningKey(ctx context.Context) (domain.SigningKey, error) {
	signer, err := s.signerOrErr()
	if err != nil {
		return domain.SigningKey{}, err
	}
	key, err := signer.GenerateKey(ctx)
	if err != nil {
		return domain.SigningKey{}, err
	}
	if err := s.auditSigning(ctx, domain.AuditActionGenerateSigningKey,
		domain.NewAuditDetail(domain.AuditDetailGenerateSigningKey, domain.AuditDetailParams{
			"key": key.KeyID,
		})); err != nil {
		return domain.SigningKey{}, err
	}
	return key, nil
}

// ImportSigningKey imports an externally supplied Ed25519 private key in the
// given format (pem-pkcs8 | openssh | raw-base64), makes it the sole active key,
// audits the action, and returns it without the private half.
func (s *Service) ImportSigningKey(
	ctx context.Context, material, format string,
) (domain.SigningKey, error) {
	signer, err := s.signerOrErr()
	if err != nil {
		return domain.SigningKey{}, err
	}
	key, err := signer.ImportKey(ctx, material, format)
	if err != nil {
		return domain.SigningKey{}, err
	}
	if err := s.auditSigning(ctx, domain.AuditActionImportSigningKey,
		domain.NewAuditDetail(domain.AuditDetailImportSigningKey, domain.AuditDetailParams{
			"key":    key.KeyID,
			"format": format,
		})); err != nil {
		return domain.SigningKey{}, err
	}
	return key, nil
}

// ListSigningKeys returns every signing key newest-first, including inactive
// public keys (connectors verify in-flight envelopes). Private material is never
// carried.
func (s *Service) ListSigningKeys(ctx context.Context) ([]domain.SigningKey, error) {
	signer, err := s.signerOrErr()
	if err != nil {
		return nil, err
	}
	return signer.ListKeys(ctx)
}

// ActivePublicKey exports the active public key in the given format
// (pem-pkcs8 | openssh | raw-base64). A missing active key reports
// domain.ErrNotFound.
func (s *Service) ActivePublicKey(ctx context.Context, format string) (string, error) {
	signer, err := s.signerOrErr()
	if err != nil {
		return "", err
	}
	return signer.ActivePublicKey(ctx, format)
}

// PublicKeyByID exports the public key bound to keyID in the given format
// (pem-pkcs8 | openssh | raw-base64). It resolves the key by id rather than by
// the active flag, so a reproduction of an order signed under a since-rotated
// key returns the exact public key that signed it. An unknown id reports
// domain.ErrNotFound.
func (s *Service) PublicKeyByID(ctx context.Context, keyID, format string) (string, error) {
	signer, err := s.signerOrErr()
	if err != nil {
		return "", err
	}
	return signer.PublicKeyByID(ctx, keyID, format)
}

// GetNoESign reports whether global eSign-off is enabled. With eSign-off on,
// approval envelopes are emitted unsigned (alg "none").
func (s *Service) GetNoESign(ctx context.Context) (bool, error) {
	signer, err := s.signerOrErr()
	if err != nil {
		return false, err
	}
	return signer.NoESign(ctx)
}

// SetNoESign sets the global eSign-off flag and audits the action.
func (s *Service) SetNoESign(ctx context.Context, off bool) error {
	signer, err := s.signerOrErr()
	if err != nil {
		return err
	}
	if err := signer.SetNoESign(ctx, off); err != nil {
		return err
	}
	code := domain.AuditDetailEnableESign
	if off {
		code = domain.AuditDetailDisableESign
	}
	return s.auditSigning(ctx, domain.AuditActionSetSigningConfig,
		domain.NewAuditDetail(code, nil))
}

// --- Submit / confirm / cancel ----------------------------------------------

// SubmitOrder runs the pre-trade pipeline for o in the given mode and issues a
// signed (or eSign-off) approval for accept, reject, or review. On accept, mode
// "hold" commits the pre-trade effects, which later execution reports settle
// or release; mode "immediate" also settles a fill at the order's own price in
// the same call. Immediate mode refuses an order without a price. A reject
// returns the reject reasons. A review rolls back the engine reservation,
// records pre_trade_review with awaiting_review status, audits the decision,
// and returns Reviews. All three verdicts use the same envelope shape. The
// approval_issued audit write after recording the decision is best-effort: a
// failure is logged rather than returned because the decision is already durable.
// missing is the caller's required choice for an order naming
// an account that does not exist yet: register it with no group and no currency,
// or fail with domain.ErrAccountMissing.
func (s *Service) SubmitOrder(
	ctx context.Context,
	o domain.Order,
	mode string,
	missing domain.MissingAccountPolicy,
) (SignedApproval, error) {
	return s.submitOrder(ctx, o, mode, missing, nil)
}

func (s *Service) submitOrder(
	ctx context.Context,
	o domain.Order,
	mode string,
	missing domain.MissingAccountPolicy,
	destination *domain.TradingDestination,
) (approval SignedApproval, resultErr error) {
	ctx, finish := node.PostCommitNotifications(ctx)
	defer func() {
		approval.AlertFailure, resultErr = finishOrderReviewNotifications(resultErr, finish())
	}()
	if isDropCopyOrder(o) {
		return SignedApproval{}, dropCopySigningError()
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return SignedApproval{}, err
	}
	scopedAccount, err := s.scope.Account(caller, o.Account)
	if err != nil {
		return SignedApproval{}, err
	}
	scopedMissing, err := s.scope.MissingAccount(caller, missing)
	if err != nil {
		return SignedApproval{}, err
	}
	// Malformed identity is refused here, not only at a surface: every caller -
	// HTTP, MCP, or an embedder - reaches the engine lane through this seam, and
	// an account registered under an unaddressable code could never be read back.
	if err := domain.ValidateAccountID(scopedAccount); err != nil {
		return SignedApproval{}, err
	}
	if err := validateMissingAccountPolicy(o.Account, missing); err != nil {
		return SignedApproval{}, err
	}
	o.Account, missing = scopedAccount, scopedMissing
	signer, err := s.signerOrErr()
	if err != nil {
		return SignedApproval{}, err
	}
	off, keyID, err := signingMode(ctx, signer)
	if err != nil {
		return SignedApproval{}, err
	}
	if mode == "" {
		return SignedApproval{}, fmt.Errorf("backend: submit mode is required: %w", domain.ErrInvalid)
	}
	if mode != SubmitModeHold && mode != SubmitModeImmediate {
		return SignedApproval{}, fmt.Errorf("backend: submit mode %q: %w", mode, domain.ErrInvalid)
	}

	// The account id was validated above, before the engine lane is entered. The
	// engine seam parses asset identifiers and enforces the trading rules.
	//
	// A caller-supplied order external id is used verbatim when valid: the order
	// is created exactly once below (submitOrder/submitImmediate record it), and
	// the returned OrderExternalID is that created id, so confirm/cancel resolve
	// the same order. Surface layers parse the wire string before this boundary;
	// a duplicate id is rejected by the store with domain.ErrAlreadyExists.

	n := s.node
	submitApprovalID, err := newNonce()
	if err != nil {
		return SignedApproval{}, err
	}

	var (
		order   domain.Order
		rejects []domain.OrderReject
		reviews []domain.ReviewMark
		verdict domain.Verdict
		issued  Attestation
		payload domain.ApprovalPayload
	)
	switch mode {
	case SubmitModeHold:
		var result engine.OrderResult
		attestFor := func(
			persisted domain.Order, submitted engine.OrderResult,
		) store.EventAttestor {
			return eventAttestor(
				signer, off, keyID, domain.AttestationRequestSubmit,
				func(event domain.OrderEvent) (domain.ApprovalPayload, bool, error) {
					eventOrder := orderForEvent(persisted, o.Account, event, caller)
					return s.buildDecisionEventPayload(eventOrder, event, decisionPayloadInputs{
						mode:                SubmitModeHold,
						approvalID:          submitApprovalID,
						verdict:             submitted.Verdict,
						rejects:             submitted.Rejects,
						reviews:             submitted.Reviews,
						settlementLockPrice: submitted.SettlementLockPrice,
					})
				},
				captureDecisionEvent(&issued, &payload),
			)
		}
		order, result, err = n.SubmitOrderWithAttestation(
			ctx, o, missing, caller, destination, attestFor)
		if err != nil {
			if auditErr := s.auditApproval(
				ctx, n, o.Account, domain.AuditActionApprovalFailed,
				domain.NewAuditDetail(domain.AuditDetailSubmitAttestationFailed, domain.AuditDetailParams{
					"error": err.Error(),
				}),
			); auditErr != nil {
				return SignedApproval{}, errors.Join(err, auditErr)
			}
			return SignedApproval{}, err
		}
		verdict = result.Verdict
		rejects = result.Rejects
		reviews = result.Reviews
	default:
		var result engine.ImmediateResult
		attestFor := func(
			persisted domain.Order, immediate engine.ImmediateResult,
		) store.EventAttestor {
			return eventAttestor(
				signer, off, keyID, domain.AttestationRequestSubmit,
				func(event domain.OrderEvent) (domain.ApprovalPayload, bool, error) {
					eventOrder := orderForEvent(persisted, o.Account, event, caller)
					return s.buildDecisionEventPayload(eventOrder, event, decisionPayloadInputs{
						mode:                SubmitModeImmediate,
						approvalID:          submitApprovalID,
						verdict:             immediate.Verdict,
						rejects:             immediate.Rejects,
						reviews:             immediate.Reviews,
						settlementLockPrice: immediate.SettlementLockPrice,
						persistence:         immediate.Persistence,
					})
				},
				captureDecisionEvent(&issued, &payload),
			)
		}
		order, result, err = n.SubmitImmediateWithAttestation(
			ctx, o, missing, caller, destination, attestFor)
		if err != nil {
			if auditErr := s.auditApproval(
				ctx, n, o.Account, domain.AuditActionApprovalFailed,
				domain.NewAuditDetail(domain.AuditDetailSubmitAttestationFailed, domain.AuditDetailParams{
					"error": err.Error(),
				}),
			); auditErr != nil {
				return SignedApproval{}, errors.Join(err, auditErr)
			}
			return SignedApproval{}, err
		}
		verdict = result.Verdict
		rejects = result.Rejects
		reviews = result.Reviews
	}

	switch verdict {
	case domain.VerdictAccept, domain.VerdictReject, domain.VerdictReview:
	default:
		return SignedApproval{}, fmt.Errorf("backend: submit order verdict %q is invalid", verdict)
	}
	if issued.SignedAttestation == "" {
		return SignedApproval{}, missingAttestationError(
			domain.AttestationRequestSubmit)
	}
	if err := s.auditApproval(
		ctx, n, o.Account, domain.AuditActionApprovalIssued,
		domain.NewAuditDetail(domain.AuditDetailIssueAttestation, domain.AuditDetailParams{
			"order": order.ExternalID.String(),
			"event": issued.EventExternalID,
		}),
	); err != nil {
		slog.Error(
			"write post-commit approval audit",
			"action", domain.AuditActionApprovalIssued,
			"order", order.ExternalID,
			"event", issued.EventExternalID,
			"error", err,
		)
	}

	return SignedApproval{
		SignedApproval:  issued.SignedAttestation,
		KeyID:           issued.KeyID,
		OrderExternalID: order.ExternalID.String(),
		Verdict:         verdict,
		Reasons:         rejectReasons(payload, rejects),
		Reviews:         reviews,
		Signed:          issued.Signed,
	}, nil
}

// SubmitDropCopyOrder submits one non-enforcing pre-trade order without ever
// creating a signed approval or lifecycle attestation. A caller-supplied
// external id is preserved; when omitted, the store assigns one. Duplicate ids
// follow the ordinary unique-store conflict path. A drop-copy reports an
// execution that already happened, so it can never reject a missing account:
// for an account the caller names, missing must be an explicit
// domain.MissingAccountCreate, enforced by the shared domain validator; the
// account scope is never asked for a policy, and the node always receives
// domain.MissingAccountCreate, whether the caller named the account or the
// scope supplied it.
func (s *Service) SubmitDropCopyOrder(
	ctx context.Context, o domain.Order, missing domain.MissingAccountPolicy,
) (domain.Order, error) {
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return domain.Order{}, err
	}
	scopedAccount, err := s.scope.Account(caller, o.Account)
	if err != nil {
		return domain.Order{}, err
	}
	// See submitOrder: identity format is a seam check, not a surface check.
	if err := domain.ValidateAccountID(scopedAccount); err != nil {
		return domain.Order{}, err
	}
	if err := validateMissingAccountPolicy(o.Account, missing); err != nil {
		return domain.Order{}, err
	}
	// The drop-copy exception binds the policy a client sent with the account
	// it named; an account the scope supplied carries no client policy.
	if o.Account != "" {
		if err := domain.ValidateDropCopyMissingAccountPolicy(missing); err != nil {
			return domain.Order{}, fmt.Errorf("backend: %w", err)
		}
	}
	o.Account = scopedAccount
	o.DropCopy = true

	n := s.node

	// A drop-copy submit must never be signed. Its pre-trade decision was not
	// enforced, so a submit attestation would falsely claim risk approval.
	return n.SubmitOrder(ctx, o, domain.MissingAccountCreate, caller)
}

func isDropCopyOrder(order domain.Order) bool {
	return order.DropCopy
}

func dropCopySigningError() error {
	// A drop-copy pre-trade decision was not enforced. Signing that decision or
	// a lifecycle shortcut would falsely claim that risk approved the order.
	return fmt.Errorf(
		"backend: drop-copy submit is unsigned; submit an explicit execution report: %w",
		domain.ErrInvalid,
	)
}

// ConfirmExecution authorizes the shortcut from the signed hold-mode accept
// approval Officer recorded at submit, then records an idempotent confirmation
// event. It never calls the engine and never changes the order status or
// balances. The node re-checks execution-report activity inside the account
// lane; after any such activity the shortcut is no longer allowed because
// Officer cannot safely infer the venue state. The post-commit
// approval_confirmed audit write is best-effort: because the operation is
// already committed, a failure is logged rather than returned.
func (s *Service) ConfirmExecution(
	ctx context.Context, orderID string,
) (domain.Order, Attestation, error) {
	order, err := domain.ParseExternalID(orderID)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}
	n := s.node

	stored, err := n.GetOrder(ctx, order)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}
	if err := s.scope.Visible(caller, stored.Order.Account); err != nil {
		return domain.Order{}, Attestation{}, err
	}
	payload, signer, err := s.authorizeShortcutSubmitVerdict(
		ctx, stored, "confirmed",
	)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}

	off, keyID, err := signingMode(ctx, signer)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}
	var att Attestation
	attest := eventAttestor(
		signer, off, keyID, domain.AttestationRequestConfirm,
		func(event domain.OrderEvent) (domain.ApprovalPayload, bool, error) {
			if event.Type != domain.OrderEventConfirmed {
				return domain.ApprovalPayload{}, false, nil
			}
			confirmedOrder := stored.Order
			confirmedOrder.Source = caller.Source
			confirmedOrder.Principal = caller.Principal
			p, err := s.buildLifecyclePayload(
				confirmedOrder, SubmitModeHold, domain.AttestationRequestConfirm,
				"confirmed", "", payload.ApprovalID)
			if err != nil {
				return domain.ApprovalPayload{}, false, err
			}
			return p, true, nil
		},
		func(got Attestation, _ domain.ApprovalPayload) {
			att = got
		},
	)
	confirmed, err := n.ConfirmOrderWithAttestation(
		ctx, order, caller, attest)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}
	if att.SignedAttestation == "" {
		var ok bool
		att, ok, err = persistedEventAttestation(
			ctx, n, order, domain.OrderEventConfirmed)
		if err != nil {
			return domain.Order{}, Attestation{}, err
		}
		if !ok {
			return domain.Order{}, Attestation{}, missingAttestationError(
				domain.AttestationRequestConfirm)
		}
	}
	detail := domain.NewAuditDetail(domain.AuditDetailConfirmApproval, domain.AuditDetailParams{
		"approval": payload.ApprovalID,
		"order":    orderID,
	})
	if err := s.auditApproval(
		ctx, n, confirmed.Account, domain.AuditActionApprovalConfirmed, detail,
	); err != nil {
		slog.Error(
			"write post-commit approval audit",
			"action", domain.AuditActionApprovalConfirmed,
			"order", orderID,
			"error", err,
		)
	}
	return confirmed, att, nil
}

// CancelOrder authorizes the shortcut from the signed hold-mode accept approval
// Officer recorded at submit, then forwards a caller-supplied terminal
// cancellation report for the untouched stored order. Officer stores and signs
// caller leaves verbatim, while forwarding that value to the engine. If any
// execution report was already recorded, the shortcut fails and the caller must
// provide an explicit report instead. The post-commit approval_cancelled audit
// write is best-effort: because the operation is already committed, a failure
// is logged rather than returned.
func (s *Service) CancelOrder(
	ctx context.Context, orderID, leavesQuantity, reason string,
) (domain.Order, Attestation, error) {
	order, err := domain.ParseExternalID(orderID)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}
	// The reason is signed into the payload and rendered verbatim into the audit
	// detail line, where a control character could forge a second record.
	if err := domain.ValidateReason(reason); err != nil {
		return domain.Order{}, Attestation{}, err
	}
	n := s.node

	stored, err := n.GetOrder(ctx, order)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}
	if err := s.scope.Visible(caller, stored.Order.Account); err != nil {
		return domain.Order{}, Attestation{}, err
	}
	payload, signer, err := s.authorizeShortcutSubmitVerdict(
		ctx, stored, "cancelled",
	)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}

	off, keyID, err := signingMode(ctx, signer)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}
	var att Attestation
	attest := eventAttestor(
		signer, off, keyID, domain.AttestationRequestCancel,
		func(event domain.OrderEvent) (domain.ApprovalPayload, bool, error) {
			if event.Type != domain.OrderEventCancelled ||
				event.Payload.ExecutionReport == nil {
				return domain.ApprovalPayload{}, false, nil
			}
			status := domain.OrderStatus(event.Payload.OrderStatus)
			if status == "" {
				return domain.ApprovalPayload{}, false, fmt.Errorf(
					"backend: cancel execution report event missing order status",
				)
			}
			persistence := engine.ExecutionReportPersistence{
				OrderStatus: status,
				Commission:  event.Payload.Commission,
				Leaves:      event.Payload.LeavesQuantity,
			}
			if event.Payload.RejectCode != "" || event.Payload.RejectReason != "" {
				persistence.Blocks = []domain.AccountBlock{{
					Account: stored.Order.Account,
					Policy:  event.Payload.RejectPolicy,
					Code:    event.Payload.RejectCode,
					Reason:  event.Payload.RejectReason,
					Details: event.Payload.RejectDetails,
				}}
			}
			cancelledOrder := stored.Order
			cancelledOrder.Status = status
			cancelledOrder.Source = caller.Source
			cancelledOrder.Principal = caller.Principal
			p, err := s.buildExecutionReportPayload(cancelledOrder, SubmitModeHold, persistence)
			if err != nil {
				return domain.ApprovalPayload{}, false, err
			}
			p.ApprovalRef = payload.ApprovalID
			p.PolicySummary = "order cancelled by shortcut"
			p.ExecutionReport = event.Payload.ExecutionReport
			p.Result.Outcome = "cancelled"
			p.RejectReason = reason
			return p, true, nil
		},
		func(got Attestation, p domain.ApprovalPayload) {
			if p.Result != nil && p.Result.OrderStatus == string(domain.OrderStatusCancelled) {
				att = got
			}
		},
	)
	cancelled, _, err := n.CancelOrderWithAttestation(
		ctx, order, leavesQuantity, caller, attest)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}
	if att.SignedAttestation == "" {
		return domain.Order{}, Attestation{}, missingAttestationError(
			domain.AttestationRequestCancel)
	}
	detail := domain.NewAuditDetail(domain.AuditDetailCancelApproval, domain.AuditDetailParams{
		"approval": payload.ApprovalID,
		"order":    orderID,
		"reason":   reason,
	})
	if err := s.auditApproval(
		ctx, n, cancelled.Account, domain.AuditActionApprovalCancelled, detail,
	); err != nil {
		slog.Error(
			"write post-commit approval audit",
			"action", domain.AuditActionApprovalCancelled,
			"order", orderID,
			"error", err,
		)
	}
	return cancelled, att, nil
}

// --- helpers ----------------------------------------------------------------

func (s *Service) authorizeShortcutSubmitVerdict(
	ctx context.Context,
	stored domain.OrderDetail,
	action string,
) (domain.ApprovalPayload, fwsigning.Service, error) {
	if err := domain.RequireOrderNotAwaitingReview(stored.Order.Status); err != nil {
		return domain.ApprovalPayload{}, nil, err
	}
	if err := s.requireNoVenueOrder(ctx, stored.Order.ExternalID); err != nil {
		return domain.ApprovalPayload{}, nil, err
	}
	if isDropCopyOrder(stored.Order) {
		return domain.ApprovalPayload{}, nil, fmt.Errorf(
			"backend: drop-copy order has no signed hold approval recorded by Officer and cannot be %s: %w",
			action, domain.ErrApprovalRequired,
		)
	}
	payload, signer, err := s.verifyRecordedApproval(
		ctx, stored, domain.OrderEventPreTradeAccepted, "pre-trade accept", action,
	)
	if err != nil {
		return domain.ApprovalPayload{}, nil, err
	}
	if payload.Mode != SubmitModeHold {
		return domain.ApprovalPayload{}, nil, fmt.Errorf(
			"backend: recorded approval %s mode %q cannot be %s: %w",
			payload.ApprovalID, payload.Mode, action, domain.ErrApprovalRequired,
		)
	}
	if payload.Verdict != domain.VerdictAccept {
		return domain.ApprovalPayload{}, nil, fmt.Errorf(
			"backend: recorded approval %s verdict %q cannot be %s: %w",
			payload.ApprovalID, payload.Verdict, action, domain.ErrApprovalRequired,
		)
	}
	authorized := isOriginalSubmitVerdict(payload)
	if (payload.RequestType == string(domain.AttestationRequestReviewConfirm) ||
		payload.RequestType == string(domain.AttestationRequestReviewForce)) &&
		payload.Result == nil && payload.ExecutionReport == nil && payload.ApprovalRef != "" {
		review, _, err := s.verifyReviewApproval(ctx, stored, action)
		if err != nil {
			return domain.ApprovalPayload{}, nil, err
		}
		authorized = payload.ApprovalRef == review.ApprovalID && payload.Mode == review.Mode
	}
	if !authorized {
		return domain.ApprovalPayload{}, nil, fmt.Errorf(
			"backend: recorded approval %s is not an original submit verdict and cannot be %s: %w",
			payload.ApprovalID, action, domain.ErrApprovalRequired,
		)
	}
	return payload, signer, nil
}

func isOriginalSubmitVerdict(payload domain.ApprovalPayload) bool {
	return payload.RequestType == string(domain.AttestationRequestSubmit) &&
		payload.Result == nil && payload.ExecutionReport == nil && payload.ApprovalRef == ""
}

// verifyRecordedApproval verifies the first enveloped event of the given type
// and its event binding, returning the payload and the signer used.
func (s *Service) verifyRecordedApproval(
	ctx context.Context,
	stored domain.OrderDetail,
	eventType domain.OrderEventType,
	label, action string,
) (domain.ApprovalPayload, fwsigning.Service, error) {
	var recorded *domain.OrderEvent
	for i := range stored.Events {
		event := &stored.Events[i]
		if event.Type == eventType &&
			event.Attestation != nil && event.Attestation.SignedEnvelope != "" {
			recorded = event
			break
		}
	}
	if recorded == nil {
		return domain.ApprovalPayload{}, nil, fmt.Errorf(
			"backend: order has no signed %s approval recorded by Officer and cannot be %s: %w",
			label, action, domain.ErrApprovalRequired,
		)
	}
	signer, err := s.signerOrErr()
	if err != nil {
		return domain.ApprovalPayload{}, nil, err
	}
	result, err := signer.Verify(
		ctx, recorded.Attestation.SignedEnvelope, verifyParamsFor(stored.Order),
	)
	if err != nil {
		if errors.Is(err, domain.ErrInvalid) ||
			errors.Is(err, domain.ErrNotFound) {
			return domain.ApprovalPayload{}, nil, fmt.Errorf(
				"backend: recorded %s approval cannot be verified for %s: %v: %w",
				label, action, err, domain.ErrApprovalRequired,
			)
		}
		return domain.ApprovalPayload{}, nil, err
	}
	payload := result.Payload
	eventID, err := domain.ParseExternalID(payload.EventExternalID)
	if err != nil {
		return domain.ApprovalPayload{}, nil, fmt.Errorf(
			"backend: recorded approval %s has an invalid pre-trade event binding and cannot be %s: %v: %w",
			payload.ApprovalID, action, err, domain.ErrApprovalRequired,
		)
	}
	if eventID != recorded.ExternalID {
		return domain.ApprovalPayload{}, nil, fmt.Errorf(
			"backend: recorded approval %s does not identify its %s event and cannot be %s: %w",
			payload.ApprovalID, label, action, domain.ErrApprovalRequired,
		)
	}
	return payload, signer, nil
}

// buildDecisionEventPayload returns an event's decision payload and whether it
// needs attestation; only immediate mode attests fill and commission events.
func (s *Service) buildDecisionEventPayload(
	order domain.Order,
	event domain.OrderEvent,
	decision decisionPayloadInputs,
) (domain.ApprovalPayload, bool, error) {
	switch event.Type {
	case domain.OrderEventSubmitted:
		p, err := buildSubmittedPayload(order, decision.mode, decision.approvalID)
		return p, err == nil, err
	case domain.OrderEventPreTradeAccepted:
		nonce, err := newNonce()
		if err != nil {
			return domain.ApprovalPayload{}, false, err
		}
		p := buildApprovalPayload(
			order, decision.mode, decision.approvalID,
			decision.settlementLockPrice, time.Now().UTC(), nonce,
		)
		p.ApprovalRef = decision.approvalRef
		return p, true, nil
	case domain.OrderEventPreTradeRejected, domain.OrderEventPreTradeReview:
		nonce, err := newNonce()
		if err != nil {
			return domain.ApprovalPayload{}, false, err
		}
		p, err := buildSubmitDecisionPayload(
			order, decision.mode, decision.approvalID,
			decision.verdict, decision.rejects, decision.reviews,
			decision.settlementLockPrice,
			time.Now().UTC(), nonce,
		)
		p.ApprovalRef = decision.approvalRef
		return p, err == nil, err
	case domain.OrderEventCommitted:
		committed := order
		committed.Status = domain.OrderStatusCommitted
		p, err := s.buildLifecyclePayload(
			committed, decision.mode, domain.AttestationRequestSubmit,
			"committed", "", decision.approvalID,
		)
		if err != nil {
			return domain.ApprovalPayload{}, false, err
		}
		return p, true, nil
	// An immediate settling event must never travel unattested. The commission
	// variant is defensive: no immediate path populates a commission today, but
	// one that settled the account without a fill would have to be signed
	// exactly like a fill.
	case domain.OrderEventFill, domain.OrderEventCommission:
		if decision.mode == SubmitModeImmediate {
			p, err := s.buildImmediateSettlementPayload(
				order, event, decision.persistence,
			)
			if err != nil {
				return domain.ApprovalPayload{}, false, err
			}
			return p, true, nil
		}
		return domain.ApprovalPayload{}, false, nil
	default:
		return domain.ApprovalPayload{}, false, nil
	}
}

// buildApprovalPayload assembles the canonical approval payload from the
// recorded order, the engine estimate, and the lifecycle timestamps. KeyID and
// Alg are set by the signer; the rest are bound here.
func buildApprovalPayload(
	order domain.Order, mode, approvalID, settlement string,
	issuedAt time.Time, nonce string,
) domain.ApprovalPayload {
	orderType := "market"
	if order.Price != "" {
		orderType = "limit"
	}
	return domain.ApprovalPayload{
		Version:         approvalPayloadVersion,
		ApprovalID:      approvalID,
		Mode:            mode,
		OrderExternalID: orderExternalID(order),
		Instrument:      order.BaseAsset + "/" + order.QuoteAsset,
		Side:            string(order.Side),
		Quantity:        order.AmountValue,
		AmountKind:      string(order.AmountKind),
		OrderType:       orderType,
		LimitPrice:      order.Price,
		PriceCurrency:   order.QuoteAsset,
		AccountID:       string(order.Account),
		Verdict:         domain.VerdictAccept,
		PolicySummary:   "accepted",
		EstimatePrice:   settlement,
		IssuedAt:        issuedAt.Format(time.RFC3339Nano),
		Nonce:           nonce,
		Principal:       order.Principal,
	}
}

// orderExternalID renders the order's opaque public handle for an approval
// payload, never a surrogate or engine id. A zero external id maps to the empty
// string so the canonical payload omits the order handle entirely.
func orderExternalID(order domain.Order) string {
	if order.ExternalID.IsZero() {
		return ""
	}
	return order.ExternalID.String()
}

func orderForEvent(
	order domain.Order,
	account domain.AccountID,
	event domain.OrderEvent,
	caller domain.Caller,
) domain.Order {
	order.ExternalID = event.Order
	order.Account = account
	order.Source = caller.Source
	order.Principal = caller.Principal
	return order
}

// buildSubmitDecisionPayload binds a rejected or review pre-trade decision to
// the same order parameters as the accept path. Its estimate is the settlement
// lock price for a held review, empty when the engine gave none. It preserves
// the ordered rejects or review marks and mirrors the first reject onto the
// singular Reject* fields.
func buildSubmitDecisionPayload(
	order domain.Order, mode, approvalID string, verdict domain.Verdict,
	rejects []domain.OrderReject, reviews []domain.ReviewMark,
	settlementLockPrice string,
	issuedAt time.Time, nonce string,
) (domain.ApprovalPayload, error) {
	var summary string
	switch verdict {
	case domain.VerdictReject:
		summary = "rejected"
	case domain.VerdictReview:
		summary = "waiting for review"
	case domain.VerdictAccept:
		return domain.ApprovalPayload{}, fmt.Errorf("backend: accept verdict requires an approval payload")
	default:
		return domain.ApprovalPayload{}, fmt.Errorf("backend: unknown submit decision verdict %q", verdict)
	}
	reject := firstReject(rejects)
	boundRejects := append([]domain.OrderReject(nil), rejects...)
	orderType := "market"
	if order.Price != "" {
		orderType = "limit"
	}
	return domain.ApprovalPayload{
		Version:         approvalPayloadVersion,
		ApprovalID:      approvalID,
		Mode:            mode,
		OrderExternalID: orderExternalID(order),
		Instrument:      order.BaseAsset + "/" + order.QuoteAsset,
		Side:            string(order.Side),
		Quantity:        order.AmountValue,
		AmountKind:      string(order.AmountKind),
		OrderType:       orderType,
		LimitPrice:      order.Price,
		PriceCurrency:   order.QuoteAsset,
		AccountID:       string(order.Account),
		Verdict:         verdict,
		PolicySummary:   summary,
		EstimatePrice:   settlementLockPrice,
		IssuedAt:        issuedAt.Format(time.RFC3339Nano),
		Nonce:           nonce,
		RejectCode:      reject.Code,
		RejectScope:     reject.Scope,
		RejectPolicy:    reject.Policy,
		RejectReason:    reject.Reason,
		RejectDetails:   reject.Details,
		Principal:       order.Principal,
		Rejects:         boundRejects,
		Reviews:         append([]domain.ReviewMark(nil), reviews...),
	}, nil
}

func buildSubmittedPayload(
	order domain.Order, mode, approvalID string,
) (domain.ApprovalPayload, error) {
	nonce, err := newNonce()
	if err != nil {
		return domain.ApprovalPayload{}, err
	}
	payload := baseAttestationPayload(
		order, mode, time.Now().UTC(), approvalID, nonce)
	payload.PolicySummary = "order submitted"
	return payload, nil
}

// baseAttestationPayload assembles the request-neutral core of an attestation
// payload: the bound order params, lifecycle timestamps, and a fresh
// approvalId/nonce. Callers stamp the verdict/result and request-specific fields.
// RequestType and EventExternalID are set later by attestEvent. It is the shared
// core the report/confirm/cancel builders extend, mirroring buildApprovalPayload.
func baseAttestationPayload(
	order domain.Order, mode string, issuedAt time.Time,
	approvalID, nonce string,
) domain.ApprovalPayload {
	orderType := "market"
	if order.Price != "" {
		orderType = "limit"
	}
	return domain.ApprovalPayload{
		Version:         approvalPayloadVersion,
		ApprovalID:      approvalID,
		Mode:            mode,
		OrderExternalID: orderExternalID(order),
		Instrument:      order.BaseAsset + "/" + order.QuoteAsset,
		Side:            string(order.Side),
		Quantity:        order.AmountValue,
		AmountKind:      string(order.AmountKind),
		OrderType:       orderType,
		LimitPrice:      order.Price,
		PriceCurrency:   order.QuoteAsset,
		AccountID:       string(order.Account),
		IssuedAt:        issuedAt.Format(time.RFC3339Nano),
		Nonce:           nonce,
		Principal:       order.Principal,
	}
}

// buildImmediateSettlementPayload assembles the attestation payload for a
// settling event of an immediate submit.
func (s *Service) buildImmediateSettlementPayload(
	order domain.Order,
	event domain.OrderEvent,
	persistence *engine.ExecutionReportPersistence,
) (domain.ApprovalPayload, error) {
	if persistence == nil {
		return domain.ApprovalPayload{}, fmt.Errorf(
			"backend: immediate execution report persistence missing",
		)
	}
	if persistence.OrderStatus == "" {
		return domain.ApprovalPayload{}, fmt.Errorf(
			"backend: immediate execution report persistence missing order status",
		)
	}
	settled := order
	settled.Status = persistence.OrderStatus
	payload, err := s.buildExecutionReportEventPayload(
		settled, SubmitModeImmediate, event, *persistence,
	)
	if err != nil {
		return domain.ApprovalPayload{}, err
	}
	payload.RequestType = string(domain.AttestationRequestExecutionReport)
	return payload, nil
}

// buildExecutionReportPayload assembles the attestation payload for an execution
// report: the bound order params plus its recorded persistence section
// (optional fill and commission, leaves, target status, and any account block
// the engine recorded). Verdict is "accept" (the report was applied); a report
// that produced an account block carries the first block onto the reject fields
// too, mirroring the fill event.
func (s *Service) buildExecutionReportPayload(
	order domain.Order,
	mode string,
	persistence engine.ExecutionReportPersistence,
) (domain.ApprovalPayload, error) {
	approvalID, err := newNonce()
	if err != nil {
		return domain.ApprovalPayload{}, err
	}
	nonce, err := newNonce()
	if err != nil {
		return domain.ApprovalPayload{}, err
	}
	issuedAt := time.Now().UTC()

	payload := baseAttestationPayload(
		order, mode, issuedAt, approvalID, nonce)
	payload.Verdict = domain.VerdictAccept
	payload.PolicySummary = "execution report applied"
	fillQuantity := ""
	fillPrice := ""
	fillLockPrice := ""
	commission := persistence.Commission
	if persistence.Trade != nil {
		fillQuantity = persistence.Trade.Quantity
		fillPrice = persistence.Trade.Price
		fillLockPrice = persistence.Trade.LockPrice
		if commission == nil {
			commission = persistence.Trade.Commission
		}
	}
	payload.Result = &domain.AttestationResult{
		Outcome:        "applied",
		FillQuantity:   fillQuantity,
		FillPrice:      fillPrice,
		FillLockPrice:  fillLockPrice,
		Commission:     commission,
		LeavesQuantity: persistence.Leaves,
		OrderStatus:    string(persistence.OrderStatus),
		Blocks:         attestationBlocks(persistence.Blocks),
	}
	if len(persistence.Blocks) > 0 {
		b := persistence.Blocks[0]
		payload.RejectCode = b.Code
		payload.RejectScope = "account"
		payload.RejectPolicy = b.Policy
		payload.RejectReason = b.Reason
		payload.RejectDetails = b.Details
	}
	return payload, nil
}

// buildLifecyclePayload assembles the attestation payload for a recorded
// lifecycle event. It binds the resulting order status and the order's own
// durable open quantity: a lifecycle event records the order's state at that
// moment, not an execution report, so report-side caller leaves has no place here.
// When approvalRef is present it links a workflow shortcut to the submit
// approval it acts on. reason, when present, is bound onto RejectReason.
func (s *Service) buildLifecyclePayload(
	order domain.Order,
	mode string,
	requestType domain.AttestationRequestType,
	outcome, reason, approvalRef string,
) (domain.ApprovalPayload, error) {
	approvalID, err := newNonce()
	if err != nil {
		return domain.ApprovalPayload{}, err
	}
	nonce, err := newNonce()
	if err != nil {
		return domain.ApprovalPayload{}, err
	}
	issuedAt := time.Now().UTC()

	payload := baseAttestationPayload(
		order, mode, issuedAt, approvalID, nonce)
	payload.Verdict = domain.VerdictAccept
	payload.ApprovalRef = approvalRef
	payload.PolicySummary = "order lifecycle recorded"
	if requestType == domain.AttestationRequestConfirm {
		payload.PolicySummary = "order confirmation recorded"
	}
	payload.Result = &domain.AttestationResult{
		Outcome:        outcome,
		LeavesQuantity: order.Leaves,
		OrderStatus:    string(order.Status),
		Blocks:         []domain.AttestationBlock{},
	}
	if reason != "" {
		payload.RejectReason = reason
	}
	return payload, nil
}

// attestationBlocks maps engine execution blocks onto the signed-payload block
// shape. It returns a non-nil (possibly empty) slice so the canonical bytes stay
// deterministic (the Result.Blocks field is always present when Result is).
func attestationBlocks(blocks []domain.AccountBlock) []domain.AttestationBlock {
	out := make([]domain.AttestationBlock, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, domain.AttestationBlock{
			Account: string(b.Account),
			Policy:  b.Policy,
			Code:    b.Code,
			Reason:  b.Reason,
			Details: b.Details,
		})
	}
	return out
}

// verifyParamsFor builds the re-bind expectation from the stored order. The
// connector contract compares each bound param to the order it will execute; the
// backend re-binds against the persisted order the approval authorises.
func verifyParamsFor(order domain.Order) fwsigning.VerifyParams {
	orderType := "market"
	if order.Price != "" {
		orderType = "limit"
	}
	return fwsigning.VerifyParams{
		OrderExternalID: orderExternalID(order),
		Instrument:      order.BaseAsset + "/" + order.QuoteAsset,
		Side:            string(order.Side),
		Quantity:        order.AmountValue,
		AmountKind:      string(order.AmountKind),
		OrderType:       orderType,
		LimitPrice:      order.Price,
		PriceCurrency:   order.QuoteAsset,
		AccountID:       string(order.Account),
	}
}

// newNonce returns a fresh random 128-bit base64url identifier.
func newNonce() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("backend: generate approval nonce: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}

// activeKeyID returns the active key id from a key list, or empty when none.
func activeKeyID(keys []domain.SigningKey) string {
	for _, k := range keys {
		if k.Active {
			return k.KeyID
		}
	}
	return ""
}

func firstReject(rejects []domain.OrderReject) domain.OrderReject {
	if len(rejects) == 0 {
		return domain.OrderReject{}
	}
	return rejects[0]
}

func rejectReasons(
	payload domain.ApprovalPayload, rejects []domain.OrderReject,
) []domain.OrderReject {
	if payload.Verdict != domain.VerdictReject {
		return nil
	}
	if len(rejects) > 0 {
		out := make([]domain.OrderReject, len(rejects))
		copy(out, rejects)
		return out
	}
	if len(payload.Rejects) > 0 {
		out := make([]domain.OrderReject, len(payload.Rejects))
		copy(out, payload.Rejects)
		return out
	}
	return []domain.OrderReject{{
		Code:    payload.RejectCode,
		Scope:   payload.RejectScope,
		Policy:  payload.RejectPolicy,
		Reason:  payload.RejectReason,
		Details: payload.RejectDetails,
	}}
}

// auditSigning records a signing-key/config action via the group node, the same
// AppendAudit path used by MCP-access writes.
func (s *Service) auditSigning(
	ctx context.Context, action domain.AuditAction, detail domain.AuditDetail,
) error {
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	if err := s.node.AppendAudit(
		ctx, store.AuditEntry{Action: action, Detail: detail}, caller,
	); err != nil {
		return fmt.Errorf("backend: audit %s: %w", action, err)
	}
	return nil
}

// auditApproval records an approval issue/confirm/cancel action on the given
// node, stamped with the account the approval authorises.
func (s *Service) auditApproval(
	ctx context.Context,
	n node.Node,
	account domain.AccountID,
	action domain.AuditAction,
	detail domain.AuditDetail,
) error {
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	if err := n.AppendAudit(ctx, store.AuditEntry{
		Action:  action,
		Account: account,
		Detail:  detail,
	}, caller); err != nil {
		return fmt.Errorf("backend: audit %s: %w", action, err)
	}
	return nil
}

// --- Event attestation (shared across submit / report / confirm / cancel) ---

// Attestation is the backend-facing result of stamping a signed attestation onto
// an order-history event. Surface layers return SignedAttestation to the caller
// so a robot receives its proof. SignedAttestation is the base64url-encoded
// signed (or eSign-off) envelope; KeyID is the signing key id (empty under
// eSign-off); Signed reports whether the envelope carries a signature.
type Attestation struct {
	// SignedAttestation is the base64url-encoded attestation envelope; empty
	// when none.
	SignedAttestation string
	// KeyID is the signing key id; empty under eSign-off or when none.
	KeyID string
	// EventExternalID is the opaque handle of the attested order-history event.
	EventExternalID string
	// Signed reports whether the envelope carries an Ed25519 signature.
	Signed bool
}
