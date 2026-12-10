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

// Package signing defines the approval signing seam used by the Officer
// backend without binding it to a concrete key-management implementation. It
// also owns the approval envelope wire form: every signer produces it, and every
// verifier and reproduction reader decodes it.
package signing

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"go.openpit.dev/officer/framework/domain"
)

// Algorithm identifiers carried in the approval envelope and payload. They are
// the stable, backend-agnostic contract shared by every issuer and verifier
// implementation.
const (
	AlgEd25519 = "ed25519" // a signed envelope
	AlgNone    = "none"    // an unsigned envelope produced under global eSign-off
)

// PreparedSigner pins one signing decision for all events of one order operation.
// Prepare resolves configuration and key material before the order changes.
// Sign runs inside the journal transaction and must not read the store.
type PreparedSigner struct {
	KeyID string
	Alg   string
	Sign  func(context.Context, domain.ApprovalPayload) (string, error)
}

// Service is the signing-and-verification seam the backend depends on to issue
// and check signed envelopes. Use ServiceOrUnavailable when a composition point
// accepts optional signing; there is no allow-all default for signing.
type Service interface {
	GenerateKey(ctx context.Context) (domain.SigningKey, error)
	ImportKey(ctx context.Context, material, format string) (domain.SigningKey, error)
	ListKeys(ctx context.Context) ([]domain.SigningKey, error)
	ActivePublicKey(ctx context.Context, format string) (string, error)
	// PublicKeyByID exports the public key bound to keyID in the given format,
	// resolving it by id rather than by the active flag so an envelope signed under a
	// rotated (now inactive) key still yields the key that actually signed it. An
	// unknown id reports domain.ErrNotFound.
	PublicKeyByID(ctx context.Context, keyID, format string) (string, error)
	Fingerprint(pub []byte) string
	Prepare(ctx context.Context) (PreparedSigner, error)
	Verify(ctx context.Context, envelope string, expect VerifyParams) (VerifyResult, error)
	NoESign(ctx context.Context) (bool, error)
	SetNoESign(ctx context.Context, off bool) error
	// Reload refreshes cached key state from committed store state after
	// backup restore.
	Reload(ctx context.Context) error
}

// ErrNotConfigured reports that no signing implementation was configured.
var ErrNotConfigured = fmt.Errorf(
	"signing: service not configured: %w",
	domain.ErrNotImplemented,
)

// ServiceOrUnavailable returns service or a nil-safe implementation that
// reports ErrNotConfigured from every operation.
func ServiceOrUnavailable(service Service) Service {
	if service == nil {
		return unavailableService{}
	}
	return service
}

// IsUnavailable reports whether service is nil or the nil-safe unavailable
// implementation returned by ServiceOrUnavailable.
func IsUnavailable(service Service) bool {
	if service == nil {
		return true
	}
	_, ok := service.(unavailableService)
	return ok
}

type unavailableService struct{}

func (unavailableService) GenerateKey(context.Context) (domain.SigningKey, error) {
	return domain.SigningKey{}, ErrNotConfigured
}

func (unavailableService) ImportKey(
	context.Context,
	string,
	string,
) (domain.SigningKey, error) {
	return domain.SigningKey{}, ErrNotConfigured
}

func (unavailableService) ListKeys(context.Context) ([]domain.SigningKey, error) {
	return nil, ErrNotConfigured
}

func (unavailableService) ActivePublicKey(context.Context, string) (string, error) {
	return "", ErrNotConfigured
}

func (unavailableService) PublicKeyByID(
	context.Context,
	string,
	string,
) (string, error) {
	return "", ErrNotConfigured
}

func (unavailableService) Fingerprint([]byte) string { return "" }

func (unavailableService) Prepare(context.Context) (PreparedSigner, error) {
	return PreparedSigner{}, ErrNotConfigured
}

func (unavailableService) Verify(
	context.Context,
	string,
	VerifyParams,
) (VerifyResult, error) {
	return VerifyResult{}, ErrNotConfigured
}

func (unavailableService) NoESign(context.Context) (bool, error) {
	return false, ErrNotConfigured
}

func (unavailableService) SetNoESign(context.Context, bool) error {
	return ErrNotConfigured
}

func (unavailableService) Reload(context.Context) error {
	// An unconfigured service has no cached key state, so there is nothing to
	// refresh and refreshing it trivially succeeds.
	return nil
}

// VerifyParams are the connector-side expectations an envelope is re-bound
// against.
// Empty fields are not checked, except those always present in the payload.
type VerifyParams struct {
	OrderExternalID string
	Instrument      string
	Venue           string
	Side            string
	Quantity        string
	AmountKind      string
	OrderType       string
	LimitPrice      string
	PriceCurrency   string
	TimeInForce     string
	AccountID       string
	AccountGroupID  string
}

// VerifyResult is the structured outcome of a successful Verify.
type VerifyResult struct {
	Payload domain.ApprovalPayload
	Signed  bool
}

// Envelope is the wire form of a signed (or eSign-off) approval. Signature is
// omitted under alg "none".
type Envelope struct {
	Approval  domain.ApprovalPayload `json:"approval"`
	Signature string                 `json:"signature,omitempty"`
	KeyID     string                 `json:"keyId,omitempty"`
	Alg       string                 `json:"alg"`
}

// CanonicalBytes returns the canonical wire bytes of payload: json.Marshal of
// the concrete struct, whose fields Go emits in declaration order.
//
// The field order of domain.ApprovalPayload defines the signed form: reordering
// its fields changes these bytes and invalidates every issued envelope.
func CanonicalBytes(payload domain.ApprovalPayload) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("signing: marshal payload: %w", err)
	}
	return raw, nil
}

// BuildEnvelope encodes env to its base64url signed-envelope form.
func BuildEnvelope(env Envelope) (string, error) {
	raw, err := json.Marshal(env)
	if err != nil {
		return "", fmt.Errorf("signing: marshal envelope: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeEnvelope decodes a base64url signed envelope back into its Envelope.
func DecodeEnvelope(envelope string) (Envelope, error) {
	raw, err := base64.RawURLEncoding.DecodeString(envelope)
	if err != nil {
		return Envelope{}, fmt.Errorf("signing: decode envelope: %w", domain.ErrInvalid)
	}
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Envelope{}, fmt.Errorf("signing: unmarshal envelope: %w", domain.ErrInvalid)
	}
	if env.Alg != env.Approval.Alg || env.KeyID != env.Approval.KeyID {
		return Envelope{}, fmt.Errorf("signing: inconsistent envelope identity: %w", domain.ErrInvalid)
	}
	switch env.Alg {
	case AlgEd25519:
		if env.KeyID == "" || env.Signature == "" {
			return Envelope{}, fmt.Errorf("signing: missing signature or key ID: %w", domain.ErrInvalid)
		}
	case AlgNone:
		if env.KeyID != "" || env.Signature != "" {
			return Envelope{}, fmt.Errorf("signing: unexpected unsigned envelope material: %w", domain.ErrInvalid)
		}
	default:
		return Envelope{}, fmt.Errorf("signing: unsupported algorithm: %w", domain.ErrInvalid)
	}
	return env, nil
}
