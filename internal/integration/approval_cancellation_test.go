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

package integration_test

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/logtest"
	appsigning "go.openpit.dev/officer/signing"
)

type approvalAuditContextNode struct {
	node.Node
}

func (n approvalAuditContextNode) AppendAudit(ctx context.Context, key node.MutationKey, entry store.AuditEntry, caller domain.Caller) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return n.Node.AppendAudit(ctx, key, entry, caller)
}

type approvalCancellationStore struct {
	store.Store
	realm *approvalCancellationRealm
}

func (s *approvalCancellationStore) ForRealm(ctx context.Context, id domain.RealmID) (store.RealmStore, error) {
	if s.realm != nil {
		return s.realm, nil
	}
	realm, err := s.Store.ForRealm(ctx, id)
	if err != nil {
		return nil, err
	}
	s.realm = &approvalCancellationRealm{RealmStore: realm}
	return s.realm, nil
}

type approvalCancellationRealm struct {
	store.RealmStore
	cancel context.CancelFunc
}

func (r *approvalCancellationRealm) SetSetting(ctx context.Context, key, value string) error {
	err := r.RealmStore.SetSetting(ctx, key, value)
	if err == nil && key == domain.SettingKeyNoESign && r.cancel != nil {
		r.cancel()
	}
	return err
}

func (r *approvalCancellationRealm) RecordOrderSubmissionWithAttestation(ctx context.Context, order domain.Order, submitted domain.OrderEvent, apply func(domain.Order) (domain.OrderSettlement, error), attest store.EventAttestor) (domain.Order, error) {
	result, err := r.RealmStore.RecordOrderSubmissionWithAttestation(ctx, order, submitted, apply, attest)
	if err == nil && r.cancel != nil {
		r.cancel()
	}
	return result, err
}

func (r *approvalCancellationRealm) RecordOrderSettlementWithAttestation(ctx context.Context, settlement domain.OrderSettlement, attest store.EventAttestor) (domain.ExternalID, error) {
	result, err := r.RealmStore.RecordOrderSettlementWithAttestation(ctx, settlement, attest)
	if err == nil && r.cancel != nil {
		r.cancel()
	}
	return result, err
}

func TestApprovalAuditSurvivesRequestCancellation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action domain.AuditAction
		event  domain.OrderEventType
		status domain.OrderStatus
	}{
		{"submit", domain.AuditActionApprovalIssued, domain.OrderEventCommitted, domain.OrderStatusCommitted},
		{"confirm", domain.AuditActionApprovalConfirmed, domain.OrderEventConfirmed, domain.OrderStatusCommitted},
		{"cancel", domain.AuditActionApprovalCancelled, domain.OrderEventCancelled, domain.OrderStatusCancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &approvalCancellationStore{Store: openLocalNodeStore(t, filepath.Join(t.TempDir(), "approval.db"))}
			target, realm := startLocalNode(t, st, engine.NewOpenPitEngineBuildFunc(), unexpectedFatalShutdown(t))
			signer, err := appsigning.New(systemCtx(), realm)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := signer.GenerateKey(systemCtx()); err != nil {
				t.Fatal(err)
			}
			node.ConfigureLocalOrderAttestor(target, backend.NewOrderAttestor(signer))
			service := newOfficerService(t, approvalAuditContextNode{Node: target}, nil, signer)
			if err := service.SetNoESign(systemCtx(), false); err != nil {
				t.Fatal(err)
			}
			for _, asset := range []string{"USD", "AAPL"} {
				if _, err := service.CreateAsset(systemCtx(), domain.Asset{Code: asset}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := service.CreateAccount(systemCtx(), domain.Account{Code: "acc-1", Currency: "USD"}, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			if _, err := target.ApplyAdjustment(systemCtx(), node.NewMutationKey(), "acc-1", "", domain.AdjustmentRequest{
				Type: domain.AdjustmentTypeDeposit, Asset: "USD",
				Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "10000"},
			}, domain.MissingAccountReject, auth.SystemCaller(), domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			caller := domain.Caller{Source: domain.SourceAPI, Principal: domain.PrincipalOperator}
			ctx, cancel := context.WithCancel(auth.ContextWithCaller(context.Background(), caller))
			defer cancel()
			var orderID string
			if tc.name != "submit" {
				token, err := service.SubmitOrder(auth.ContextWithCaller(context.Background(), caller), sampleOrder(), backend.SubmitModeHold, domain.MissingAccountReject)
				if err != nil {
					t.Fatal(err)
				}
				orderID = token.OrderExternalID
			}
			before, err := target.ListAudit(context.Background(), 100)
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			logtest.SetDefault(t, slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError}))
			st.realm.cancel = cancel
			switch tc.name {
			case "submit":
				token, err := service.SubmitOrder(ctx, sampleOrder(), backend.SubmitModeHold, domain.MissingAccountReject)
				if err != nil {
					t.Fatal(err)
				}
				if token.SignedApproval == "" {
					t.Fatal("submit returned no signed approval")
				}
				orderID = token.OrderExternalID
			case "confirm":
				_, attestation, err := service.ConfirmExecution(ctx, orderID)
				if err != nil {
					t.Fatal(err)
				}
				if attestation.SignedAttestation == "" {
					t.Fatal("confirm returned no signed attestation")
				}
			case "cancel":
				_, attestation, err := service.CancelOrder(ctx, orderID, "10", "operator")
				if err != nil {
					t.Fatal(err)
				}
				if attestation.SignedAttestation == "" {
					t.Fatal("cancel returned no signed attestation")
				}
			}
			if ctx.Err() == nil {
				t.Fatal("store did not cancel request after commit")
			}
			detail, err := target.GetOrder(context.Background(), domain.ExternalID(orderID))
			if err != nil {
				t.Fatal(err)
			}
			if detail.Order.Status != tc.status {
				t.Errorf("stored status = %s, want %s", detail.Order.Status, tc.status)
			}
			signed := false
			for _, event := range detail.Events {
				if event.Type == tc.event && event.Attestation != nil && event.Attestation.SignedEnvelope != "" {
					signed = true
				}
			}
			if !signed {
				t.Errorf("stored order has no signed %s event", tc.event)
			}
			rows, err := target.ListAudit(context.Background(), 100)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, row := range rows[:len(rows)-len(before)] {
				if row.Action == tc.action && row.Actor == caller.Principal && row.Source == caller.Source {
					found = true
				}
			}
			if !found {
				t.Errorf("committed approval has no %s audit", tc.action)
			}
			if logs.Len() != 0 {
				t.Errorf("post-commit errors logged: %s", logs.String())
			}
		})
	}
}

func TestSigningSettingsAuditSurvivesRequestCancellation(t *testing.T) {
	st := &approvalCancellationStore{Store: openLocalNodeStore(t, filepath.Join(t.TempDir(), "signing.db"))}
	target, realm := startLocalNode(t, st, engine.NewOpenPitEngineBuildFunc(), unexpectedFatalShutdown(t))
	signer, err := appsigning.New(systemCtx(), realm)
	if err != nil {
		t.Fatal(err)
	}
	service := newOfficerService(t, approvalAuditContextNode{Node: target}, nil, signer)
	if err := service.SetNoESign(systemCtx(), false); err != nil {
		t.Fatal(err)
	}
	before, err := target.ListAudit(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	caller := domain.Caller{Source: domain.SourceAPI, Principal: domain.PrincipalOperator}
	ctx, cancel := context.WithCancel(auth.ContextWithCaller(context.Background(), caller))
	defer cancel()
	st.realm.cancel = cancel
	if err := service.SetNoESign(ctx, true); err != nil {
		t.Fatalf("SetNoESign after committed cancellation: %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("store did not cancel request after commit")
	}
	value, ok, err := realm.GetSetting(context.Background(), domain.SettingKeyNoESign)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || value != "1" {
		t.Fatalf("stored no_esign = %q, present = %t, want 1", value, ok)
	}
	rows, err := target.ListAudit(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(before)+1 {
		t.Fatalf("audit rows = %d, want %d", len(rows), len(before)+1)
	}
	row := rows[0]
	if row.Action != domain.AuditActionSetSigningConfig || row.Detail.Code != domain.AuditDetailDisableESign ||
		row.Actor != caller.Principal || row.Source != caller.Source {
		t.Errorf("signing settings audit = %+v, want disable eSign by %+v", row, caller)
	}
}
