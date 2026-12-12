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

package node

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"go.openpit.dev/openpit/asyncengine"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/store/storetest"
)

type panicAccountAdjustmentRecordRealm struct {
	store.RealmStore
	err error
}

func (s *panicAccountAdjustmentRecordRealm) RecordAccountAdjustment(
	context.Context, store.AccountAdjustmentPersistence,
) (domain.AccountAdjustmentRecord, error) {
	panic(s.err)
}

// callerGoneAdjustmentRealm cancels the request before it records the
// adjustment the engine has already applied.
type callerGoneAdjustmentRealm struct {
	store.RealmStore
	cancel context.CancelFunc
}

func (s *callerGoneAdjustmentRealm) RecordAccountAdjustment(
	ctx context.Context, in store.AccountAdjustmentPersistence,
) (domain.AccountAdjustmentRecord, error) {
	s.cancel()
	if err := ctx.Err(); err != nil {
		return domain.AccountAdjustmentRecord{}, err
	}
	return s.RealmStore.RecordAccountAdjustment(ctx, in)
}

// An operator who closes the page must not stop Officer: an adjustment the
// engine applied is recorded even when its request is gone.
func TestLocalNode_ApplyAdjustmentRecordedAfterCallerIsGone(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := newRealmWrapStore(newMemoryStore("node.db"), func(r store.RealmStore) store.RealmStore {
		return &callerGoneAdjustmentRealm{RealmStore: r, cancel: cancel}
	})
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{BalanceDelta: "5", BalanceResult: "5"}
	n := newTestNodeWithStore(t, st, eng, failOnFatal(t))
	seedTestAccount(t, n.realm, "acc-1")

	if _, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeDeposit,
			Asset:   "USD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "5"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("ApplyAdjustment = %v, want the applied adjustment recorded", err)
	}
	if ctx.Err() == nil {
		t.Fatal("the request was not cancelled")
	}
	rows, err := n.realm.ListAdjustments(context.Background(), "acc-1", "", 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("adjustments = %+v, %v, want one", rows, err)
	}
}

func TestLocalNode_ApplyAdjustmentHonorsSuppliedExternalID(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		BalanceDelta: "100", BalanceResult: "100",
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	supplied := externalID(t, "supplied-adj-id")
	req := domain.AdjustmentRequest{
		Type:  domain.AdjustmentTypeDeposit,
		Asset: "USD",
		Balance: &domain.AdjustmentAmount{
			Mode: domain.AdjustmentModeDelta, Value: "100",
		},
	}
	rec, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", supplied, req, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}
	if rec.ExternalID != supplied {
		t.Fatalf("record id = %q, want supplied %q", rec.ExternalID, supplied)
	}
	records, err := st.ListAdjustments(ctx, "acc-1", "", 10)
	if err != nil {
		t.Fatalf("ListAdjustments: %v", err)
	}
	if len(records) != 1 || records[0].ExternalID != supplied {
		t.Fatalf("stored adjustments = %+v, want one under supplied id", records)
	}

	// A second adjustment reusing the supplied id conflicts, and the message
	// tells a repeat from a correction.
	seedTestAccount(t, st, "acc-2")
	delta := func(value string) *domain.AdjustmentAmount {
		return &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: value}
	}
	for _, tc := range []struct {
		name    string
		account domain.AccountID
		change  func(*domain.AdjustmentRequest)
		want    string
	}{
		{"repeat", "acc-1", func(*domain.AdjustmentRequest) {},
			`adjustment "supplied-adj-id": already exists`},
		{"same amount written otherwise", "acc-1", func(r *domain.AdjustmentRequest) { r.Balance = delta("100.00") },
			`adjustment "supplied-adj-id": already exists`},
		{"another amount", "acc-1", func(r *domain.AdjustmentRequest) { r.Balance = delta("60") },
			`adjustment "supplied-adj-id" is recorded with balance delta 100, not delta 60: already exists`},
		{"another field", "acc-1", func(r *domain.AdjustmentRequest) { r.Balance, r.Held = nil, delta("100") },
			`adjustment "supplied-adj-id" is recorded with balance delta 100, not none; held none, not delta 100: already exists`},
		{"every other field", "acc-1", func(r *domain.AdjustmentRequest) {
			bounds := &domain.AdjustmentBounds{Lower: "1", Upper: "2"}
			r.Type, r.Asset = domain.AdjustmentTypeCorrection, "EUR"
			r.AverageEntryPrice, r.RealizedPnl, r.RealizedPnlHaltReason = "3", "4", domain.PnlHaltReasonMissingFx
			r.BalanceBounds, r.HeldBounds, r.IncomingBounds = bounds, bounds, bounds
			r.Incoming = delta("5")
			r.ShortProceeds = &domain.ShortProceedsAdjustment{Currency: "USD", Amount: *delta("6"), CostBasis: "7"}
		}, `adjustment "supplied-adj-id" is recorded with type deposit, not correction; asset USD, not EUR; ` +
			`averageEntryPrice none, not 3; realizedPnl none, not 4; realizedPnlHaltReason none, not missing_fx; ` +
			`balanceBounds.lower none, not 1; balanceBounds.upper none, not 2; ` +
			`heldBounds.lower none, not 1; heldBounds.upper none, not 2; incoming none, not delta 5; ` +
			`incomingBounds.lower none, not 1; incomingBounds.upper none, not 2; ` +
			`shortProceeds none, not USD delta 6; shortProceeds.costBasis none, not 7: already exists`},
		{"another account", "acc-2", func(r *domain.AdjustmentRequest) { r.Balance = delta("60") },
			`adjustment "supplied-adj-id" is recorded for another account: already exists`},
	} {
		sent := req
		tc.change(&sent)
		_, err = n.ApplyAdjustment(ctx, NewMutationKey(), tc.account, supplied, sent, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
		if !errors.Is(err, domain.ErrAlreadyExists) || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %s", tc.name, err, tc.want)
		}
	}
	if len(eng.adjustmentCalls) != 1 {
		t.Fatalf("engine adjustment calls = %+v, want one", eng.adjustmentCalls)
	}
}

func TestLocalNode_ApplyAdjustmentExternalIDProceedsCost(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, recorded, sent, difference string
	}{
		{name: "unknown"},
		{name: "unknown to zero", sent: "0", difference: "none, not 0"},
		{name: "zero to unknown", recorded: "0", difference: "0, not none"},
		{name: "another cost", recorded: "3", sent: "4", difference: "3, not 4"},
		{name: "equal signed costs", recorded: "-3", sent: "-3.00"},
		{name: "equal zeros", recorded: "0", sent: "-0.00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			eng := newFakeEngine()
			eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
				ShortProceeds: []domain.ShortProceedsOutcome{{
					Currency: "EUR", Delta: "2", Absolute: "2", CostBasis: tc.recorded,
				}},
			}
			n, st := newTestNode(t, eng)
			seedTestAccount(t, st, "acc-1")
			req := domain.AdjustmentRequest{
				Type: domain.AdjustmentTypeCorrection, Asset: "AAPL",
				ShortProceeds: &domain.ShortProceedsAdjustment{
					Currency: "EUR",
					Amount: domain.AdjustmentAmount{
						Mode: domain.AdjustmentModeAbsolute, Value: "2",
					},
					CostBasis: tc.recorded,
				},
			}
			id := externalID(t, "proceeds-cost")
			if _, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", id, req,
				domain.MissingAccountReject, testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("record adjustment: %v", err)
			}
			sent := req
			proceeds := *req.ShortProceeds
			proceeds.CostBasis = tc.sent
			sent.ShortProceeds = &proceeds
			_, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", id, sent,
				domain.MissingAccountReject, testCaller, domain.MissingAssetReject)
			want := `adjustment "proceeds-cost": already exists`
			if tc.difference != "" {
				want = `adjustment "proceeds-cost" is recorded with shortProceeds.costBasis ` +
					tc.difference + ": already exists"
			}
			if !errors.Is(err, domain.ErrAlreadyExists) || err.Error() != want {
				t.Fatalf("repeat adjustment: %v, want %s", err, want)
			}
			if len(eng.adjustmentCalls) != 1 {
				t.Fatalf("engine adjustment calls = %d, want 1", len(eng.adjustmentCalls))
			}
		})
	}
}

// heldAdjustmentRealm holds the first record of an applied adjustment until
// release is closed.
type heldAdjustmentRealm struct {
	store.RealmStore
	calls   atomic.Int32
	release chan struct{}
}

func (s *heldAdjustmentRealm) RecordAccountAdjustment(
	ctx context.Context, in store.AccountAdjustmentPersistence,
) (domain.AccountAdjustmentRecord, error) {
	if s.calls.Add(1) == 1 {
		<-s.release
	}
	return s.RealmStore.RecordAccountAdjustment(ctx, in)
}

// A client that repeats a request while the first one still runs must not stop
// Officer: one adjustment applies and the other is refused, whichever account
// it names.
func TestLocalNode_ApplyAdjustmentConcurrentExternalID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		account domain.AccountID
		cancel  bool
		want    string
	}{
		{name: "same account", account: "acc-1", want: `adjustment "div-1": already exists`},
		{name: "another account", account: "acc-2", want: `adjustment "div-1" is recorded for another account: already exists`},
		{name: "repeat gone", account: "acc-1", cancel: true, want: `wait for adjustment "div-1": context canceled`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				eng := newFakeEngine()
				defer eng.Stop()
				eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{BalanceDelta: "5", BalanceResult: "5"}
				n, r := newTestNode(t, eng)
				seedTestAccount(t, r, "acc-1")
				seedTestAccount(t, r, "acc-2")
				held := &heldAdjustmentRealm{RealmStore: r, release: make(chan struct{})}
				n.realm = held
				apply := func(ctx context.Context, account domain.AccountID) <-chan error {
					result := make(chan error, 1)
					go func() {
						_, err := n.ApplyAdjustment(ctx, NewMutationKey(), account, "div-1", domain.AdjustmentRequest{
							Type: domain.AdjustmentTypeDeposit, Asset: "USD",
							Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "5"},
						}, domain.MissingAccountReject, testCaller, domain.MissingAssetReject)
						result <- err
					}()
					synctest.Wait()
					return result
				}
				first := apply(t.Context(), "acc-1")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				second := apply(ctx, tc.account)
				if tc.cancel {
					cancel()
					synctest.Wait()
				}
				close(held.release)
				if err := <-first; err != nil {
					t.Errorf("first: %v", err)
				}
				if err := <-second; err == nil || err.Error() != tc.want {
					t.Errorf("second: error = %v, want %s", err, tc.want)
				}
				if len(eng.adjustmentCalls) != 1 {
					t.Errorf("engine adjustment calls = %+v, want one", eng.adjustmentCalls)
				}
			})
		})
	}
}

// restoredAdjustmentRealm restores an adjustment right after the first check of
// its id.
type restoredAdjustmentRealm struct {
	store.RealmStore
	restore func()
}

func (s *restoredAdjustmentRealm) ListAdjustmentRows(
	ctx context.Context, filter store.AdjustmentListFilter,
) (store.AdjustmentListPage, error) {
	page, err := s.RealmStore.ListAdjustmentRows(ctx, filter)
	if s.restore != nil {
		s.restore()
		s.restore = nil
	}
	return page, err
}

// An archive restored while an adjustment waits for its lane may bring its id:
// the engine must not apply it then.
func TestLocalNode_ApplyAdjustmentExternalIDRestored(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, r := newTestNode(t, eng)
	seedTestAccount(t, r, "acc-1")
	req := domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeDeposit, Asset: "USD",
		Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "5"},
	}
	n.realm = &restoredAdjustmentRealm{RealmStore: r, restore: func() {
		if _, err := r.RecordAccountAdjustment(t.Context(), store.AccountAdjustmentPersistence{
			Adjustment: domain.AccountAdjustmentRecord{
				ExternalID: "div-1", Account: "acc-1", Asset: "USD", Source: testCaller.Source, Principal: testCaller.Principal,
				Request: req, Accepted: &domain.AdjustmentOutcomeAccepted{BalanceDelta: "5", BalanceResult: "5"},
			},
		}); err != nil {
			t.Fatalf("restore: %v", err)
		}
	}}
	_, err := n.ApplyAdjustment(t.Context(), NewMutationKey(), "acc-1", "div-1", req, domain.MissingAccountReject, testCaller, domain.MissingAssetReject)
	if !errors.Is(err, domain.ErrAlreadyExists) {
		t.Errorf("error = %v, want ErrAlreadyExists", err)
	}
	if len(eng.adjustmentCalls) != 0 {
		t.Errorf("engine adjustment calls = %+v, want none", eng.adjustmentCalls)
	}
}

// An id is taken only by a recorded adjustment: one that changed nothing leaves
// it free.
func TestLocalNode_ApplyAdjustmentExternalIDFreeAfterNoChange(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	seedTestAccount(t, st, "acc-1")
	apply := func() error {
		_, err := n.ApplyAdjustment(t.Context(), NewMutationKey(), "acc-1", "div-1", domain.AdjustmentRequest{
			Type: domain.AdjustmentTypeDeposit, Asset: "USD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "5"},
		}, domain.MissingAccountReject, testCaller, domain.MissingAssetReject)
		return err
	}
	eng.adjustmentNoop = true
	if err := apply(); !errors.Is(err, domain.ErrNoChange) {
		t.Fatalf("first: error = %v, want ErrNoChange", err)
	}
	eng.adjustmentNoop = false
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{BalanceDelta: "5", BalanceResult: "5"}
	if err := apply(); err != nil {
		t.Fatalf("second: %v", err)
	}
}

// An empty per-request result for a zero balance delta records nothing.
func TestLocalNode_ApplyAdjustmentNoChangeDoesNotPersist(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentNoop = true
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	_, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeCorrection,
			Asset:   "USD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrNoChange) {
		t.Fatalf("ApplyAdjustment error = %v, want ErrNoChange", err)
	}
	if len(eng.adjustmentCalls) != 1 {
		t.Fatalf("engine adjustment calls = %+v, want one", eng.adjustmentCalls)
	}
	records, err := st.ListAdjustments(ctx, "acc-1", "", 10)
	if err != nil {
		t.Fatalf("ListAdjustments: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("stored adjustments = %+v, want none", records)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionAdjustment},
		Account: "acc-1",
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("audit rows = %+v, want none", rows)
	}
}

// TestLocalNode_ApplyAdjustmentRefusesMissingOrUnknownType checks that a
// request without a known type is refused before anything else runs: against
// an unknown account and asset under MissingAccountCreate, neither is created,
// the engine is not called, and no record or audit row of any kind is written.
func TestLocalNode_ApplyAdjustmentRefusesMissingOrUnknownType(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		typ        domain.AdjustmentType
		constraint string
	}{
		{name: "missing", constraint: "required"},
		{name: "unknown", typ: "rebate", constraint: "unsupported_value"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{BalanceDelta: "100", BalanceResult: "100"}
			n, st := newTestNode(t, eng)
			ctx := context.Background()

			auditBefore, err := st.ListAudit(ctx, 10)
			if err != nil {
				t.Fatalf("ListAudit: %v", err)
			}

			account := domain.AccountID("acc-new")
			_, err = n.ApplyAdjustment(ctx, NewMutationKey(), account, domain.ExternalID(""),
				domain.AdjustmentRequest{
					Type:    test.typ,
					Asset:   "GOLD",
					Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "100"},
				}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("ApplyAdjustment(type %q) = %v, want ErrInvalid", test.typ, err)
			}
			if got := domain.ValidationPointer(err); got != "/type" {
				t.Fatalf("ApplyAdjustment error pointer = %q, want %q", got, "/type")
			}
			if got := domain.ValidationConstraint(err); got != test.constraint {
				t.Fatalf("ApplyAdjustment error constraint = %q, want %q", got, test.constraint)
			}
			if _, ok, err := st.GetAccount(ctx, account); err != nil || ok {
				t.Fatalf("GetAccount(%s) = ok %v err %v, want absent", account, ok, err)
			}
			if _, ok, err := st.GetAsset(ctx, "GOLD"); err != nil || ok {
				t.Fatalf("GetAsset(GOLD) = ok %v err %v, want no asset side effect", ok, err)
			}
			if len(eng.adjustmentCalls) != 0 {
				t.Fatalf("engine adjustment calls = %+v, want none", eng.adjustmentCalls)
			}
			records, err := st.ListAdjustments(ctx, "", "", 10)
			if err != nil {
				t.Fatalf("ListAdjustments: %v", err)
			}
			if len(records) != 0 {
				t.Fatalf("stored adjustments = %+v, want none", records)
			}
			rows, err := st.ListAudit(ctx, 10)
			if err != nil {
				t.Fatalf("ListAudit: %v", err)
			}
			if len(rows) != len(auditBefore) {
				t.Fatalf("audit rows = %+v, want only the pre-call %+v", rows, auditBefore)
			}
		})
	}
}

// TestLocalNode_ApplyAdjustmentAuditCarriesTypeAndSuppliedID checks the audit
// detail names the adjustment type and the producer-supplied reference, and
// leaves the reference out when the store mints the id.
func TestLocalNode_ApplyAdjustmentAuditCarriesTypeAndSuppliedID(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{BalanceDelta: "-1", BalanceResult: "-1"}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	feeRef := externalID(t, "trading:conn-1:fee:F-1")
	if _, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", feeRef,
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeVenueFee,
			Asset:   "USD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "-1"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("ApplyAdjustment(venue fee): %v", err)
	}
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{BalanceDelta: "5", BalanceResult: "4"}
	if _, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeDeposit,
			Asset:   "USD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "5"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("ApplyAdjustment(deposit): %v", err)
	}

	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionAdjustment},
		Account: "acc-1",
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	details := make([]string, 0, len(rows))
	for _, row := range rows {
		details = append(details, row.Detail.Text)
	}
	for _, want := range []string{
		"Adjustment for account acc-1, asset USD, type venue_fee, ID trading:conn-1:fee:F-1: accepted",
		"Adjustment for account acc-1, asset USD, type deposit: accepted",
	} {
		if !slices.Contains(details, want) {
			t.Fatalf("audit details = %q, want %q", details, want)
		}
	}
}

func TestLocalNode_ApplyAdjustmentRejectsAverageOnlyForMissingBalance(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{AverageEntryPrice: "1"}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	_, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "USD", AverageEntryPrice: "1"}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrNoChange) {
		t.Fatalf("ApplyAdjustment error = %v, want ErrNoChange", err)
	}
	if len(eng.adjustmentCalls) != 1 {
		t.Fatalf("engine adjustment calls = %+v, want one validation call", eng.adjustmentCalls)
	}
	records, err := st.ListAdjustments(ctx, "acc-1", "", 10)
	if err != nil {
		t.Fatalf("ListAdjustments: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("stored adjustments = %+v, want none", records)
	}
}

func TestLocalNode_ApplyAdjustmentDoesNotInventRealizedPnl(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		BalanceDelta: "1", BalanceResult: "1", AverageEntryPrice: "99",
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	_, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:  domain.AdjustmentTypeCorrection,
			Asset: "BTC", AverageEntryPrice: "99",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "1"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}
	if len(eng.adjustmentCalls) != 1 || eng.adjustmentCalls[0].req.RealizedPnl != "" {
		t.Fatalf("engine adjustment calls = %+v, want caller's empty realized PnL", eng.adjustmentCalls)
	}
	stored, ok, err := st.GetBalance(ctx, "acc-1", "BTC")
	if err != nil || !ok {
		t.Fatalf("GetBalance: ok=%v err=%v", ok, err)
	}
	if stored.RealizedPnlHaltReason != "" {
		t.Fatalf("stored halt = %q, want unset", stored.RealizedPnlHaltReason)
	}
	if stored.RealizedPnl != "" {
		t.Fatalf("stored realized pnl = %q, want unset", stored.RealizedPnl)
	}
}

func TestLocalNode_AdjustedBalanceKeepsRealizedPnlState(t *testing.T) {
	t.Parallel()
	storetest.CheckAdjustmentPnl(t, func(t *testing.T) store.RealmStore {
		r := newMemoryStore("node.db").realm
		seedTestAccount(t, r, "acc-1")
		createCurrencyAssets(t, r, "AAPL")
		if _, ok, err := r.GetAsset(t.Context(), "AAPL"); err != nil || !ok {
			t.Fatalf("AAPL asset: ok=%v err=%v", ok, err)
		}
		return r
	})
}

// balanceReadChainProbeRealm records balance reads during adjustment processing.
type balanceReadChainProbeRealm struct {
	store.RealmStore
	reads int
}

func (s *balanceReadChainProbeRealm) GetBalance(
	ctx context.Context, account domain.AccountID, asset string,
) (domain.Balance, bool, error) {
	s.reads++
	return s.RealmStore.GetBalance(ctx, account, asset)
}

// TestLocalNode_ApplyAdjustmentDoesNotReplayStoredRealizedPnl asserts that a
// stored value is not injected when the caller only changes average entry price.
func TestLocalNode_ApplyAdjustmentDoesNotReplayStoredRealizedPnl(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		BalanceDelta: "0", BalanceResult: "1", AverageEntryPrice: "101",
	}
	var probe *balanceReadChainProbeRealm
	st := newRealmWrapStore(newMemoryStore("node.db"), func(r store.RealmStore) store.RealmStore {
		probe = &balanceReadChainProbeRealm{RealmStore: r}
		return probe
	})
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	n := newTestNodeWithStore(t, st, eng, failOnFatal(t))
	seedTestAccount(t, n.realm, "acc-1")
	if err := n.realm.UpsertBalance(ctx, domain.Balance{
		Account: "acc-1", Asset: "USD", Available: "1",
		RealizedPnl: "12.5", AverageEntryPrice: "100",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	// Average entry price is present but realized P&L is deliberately absent.
	rec, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:  domain.AdjustmentTypeCorrection,
			Asset: "USD", AverageEntryPrice: "101",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "1"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}

	if probe.reads != 0 {
		t.Fatalf("balance reads = %d, want 0", probe.reads)
	}
	if len(eng.adjustmentCalls) != 1 || eng.adjustmentCalls[0].req.RealizedPnl != "" {
		t.Fatalf("engine adjustment calls = %+v, want caller's empty realized PnL",
			eng.adjustmentCalls)
	}
	if rec.Request.RealizedPnl != "" {
		t.Fatalf("returned record request realized pnl = %q, want the caller's original (empty)",
			rec.Request.RealizedPnl)
	}

	records, err := n.realm.ListAdjustments(ctx, "acc-1", "", 10)
	if err != nil {
		t.Fatalf("ListAdjustments: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("stored adjustments = %+v, want one", records)
	}
	if records[0].Request.RealizedPnl != "" {
		t.Fatalf("persisted request realized pnl = %q, want the caller's original (empty)",
			records[0].Request.RealizedPnl)
	}
	if records[0].Request.AverageEntryPrice != "101" {
		t.Fatalf("persisted request average entry price = %q, want the submitted 101",
			records[0].Request.AverageEntryPrice)
	}
	if records[0].Accepted == nil ||
		records[0].Accepted.RealizedPnlHaltReason != "" || records[0].Accepted.RealizedPnlResult != "" {
		t.Fatalf("accepted outcome = %+v, want no realized P&L change", records[0].Accepted)
	}
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{AverageEntryPrice: "102"}
	_, err = n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", "", domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeCorrection, Asset: "USD", AverageEntryPrice: "102",
	}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil || probe.reads != 1 {
		t.Fatalf("average-only reads = %d, want 1, err = %v", probe.reads, err)
	}
	if b, ok, err := probe.RealmStore.GetBalance(ctx, "acc-1", "USD"); err != nil || !ok || b.AverageEntryPrice != "102" {
		t.Fatalf("average-only balance = %+v, want average 102, ok=%v err=%v", b, ok, err)
	}
}

func TestLocalNode_SetBalanceRealizedPnlPersistsAdjustmentRecord(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		RealizedPnlDelta:  "-12.50",
		RealizedPnlResult: "-12.50",
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	balance, err := n.SetBalanceRealizedPnl(
		ctx, NewMutationKey(),
		"acc-1",
		"USD",
		"-12.50",
		domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate,
	)
	if err != nil {
		t.Fatalf("SetBalanceRealizedPnl: %v", err)
	}
	if balance.RealizedPnl != "-12.50" {
		t.Fatalf("realized pnl = %q, want -12.50", balance.RealizedPnl)
	}
	if len(eng.adjustmentCalls) != 1 || eng.adjustmentCalls[0].req.RealizedPnl != "-12.50" {
		t.Fatalf("engine adjustment calls = %+v, want realized pnl forwarded once", eng.adjustmentCalls)
	}
	records, err := st.ListAdjustments(ctx, "acc-1", "", 10)
	if err != nil {
		t.Fatalf("ListAdjustments: %v", err)
	}
	if len(records) != 1 ||
		records[0].Request.RealizedPnl != "-12.50" ||
		records[0].Accepted == nil {
		t.Fatalf("stored adjustments = %+v, want realized pnl adjustment", records)
	}
	if records[0].Request.Type != domain.AdjustmentTypeCorrection {
		t.Fatalf("stored adjustment type = %q, want correction", records[0].Request.Type)
	}
	// The recorded values are the engine outcome, without Officer recomputing it.
	if records[0].Accepted.RealizedPnlResult != "-12.50" ||
		records[0].Accepted.RealizedPnlDelta != "-12.50" {
		t.Fatalf("accepted outcome = %+v, want result -12.50 delta -12.50",
			records[0].Accepted)
	}
	stored, ok, err := st.GetBalance(ctx, "acc-1", "USD")
	if err != nil {
		t.Fatalf("GetBalance: %v", err)
	}
	if !ok || stored.RealizedPnl != "-12.50" {
		t.Fatalf("stored balance = %+v ok=%v, want realized pnl -12.50", stored, ok)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionAdjustment},
		Account: "acc-1",
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 1 ||
		rows[0].Detail.Text != "Adjustment for account acc-1, asset USD, type correction: accepted" {
		t.Fatalf("audit rows = %+v, want engine adjustment detail", rows)
	}
}

func TestLocalNode_SetBalanceRealizedPnlKeepsAccountCurrencyAfterDeletingFinalRow(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		RealizedPnlDelta:  "0",
		RealizedPnlResult: "0",
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := st.CreateAccount(ctx, domain.Account{
		Code:     "acc-1",
		Currency: "USD",
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	balance, err := n.SetBalanceRealizedPnl(
		ctx, NewMutationKey(), "acc-1", "USD", "0", domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate,
	)
	if err != nil {
		t.Fatalf("SetBalanceRealizedPnl: %v", err)
	}
	if balance.RealizedPnl != "0" || balance.AccountCurrency != "USD" {
		t.Fatalf("balance = %+v, want zero realized PnL in USD", balance)
	}
	if _, ok, err := st.GetBalance(ctx, "acc-1", "USD"); err != nil || ok {
		t.Fatalf("GetBalance(deleted) = ok %v err %v, want no balance row", ok, err)
	}
}

func TestLocalNode_SetBalanceRealizedPnlClearsOnlyPositionHalt(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		RealizedPnlDelta:  "5",
		RealizedPnlResult: "5",
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := st.CreateAccount(ctx, domain.Account{
		Code:          "acc-1",
		PnlHaltReason: domain.PnlHaltReasonArithmeticOverflow,
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account:               "acc-1",
		Asset:                 "USD",
		RealizedPnlHaltReason: domain.PnlHaltReasonMissingCostBasis,
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	balance, err := n.SetBalanceRealizedPnl(
		ctx, NewMutationKey(),
		"acc-1",
		"USD",
		"5",
		domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate,
	)
	if err != nil {
		t.Fatalf("SetBalanceRealizedPnl: %v", err)
	}
	if balance.RealizedPnlHaltReason != "" {
		t.Fatalf(
			"balance halt = %q, want cleared",
			balance.RealizedPnlHaltReason,
		)
	}
	stored, ok, err := st.GetBalance(ctx, "acc-1", "USD")
	if err != nil || !ok || stored.RealizedPnl != "5" || stored.RealizedPnlHaltReason != "" {
		t.Fatalf("stored position P&L = %q/%q ok=%v err=%v, want 5 without halt", stored.RealizedPnl, stored.RealizedPnlHaltReason, ok, err)
	}
	account, ok, err := st.GetAccount(ctx, "acc-1")
	if err != nil || !ok {
		t.Fatalf("GetAccount: ok=%v err=%v", ok, err)
	}
	if account.PnlHaltReason != domain.PnlHaltReasonArithmeticOverflow {
		t.Fatalf(
			"account halt = %q, want preserved arithmetic_overflow",
			account.PnlHaltReason,
		)
	}
}

func TestLocalNode_RealizedPnlPersistenceUsesOneWriterPerRequest(t *testing.T) {
	t.Parallel()
	var probe *accountAdjustmentRecordProbeRealm
	st := newRealmWrapStore(newMemoryStore("node.db"), func(r store.RealmStore) store.RealmStore {
		probe = &accountAdjustmentRecordProbeRealm{RealmStore: r}
		return probe
	})
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		BalanceDelta:      "10",
		BalanceResult:     "10",
		RealizedPnlDelta:  "99",
		RealizedPnlResult: "99",
		AverageEntryPrice: "88",
	}
	n := newTestNodeWithStore(t, st, eng, failOnFatal(t))
	seedTestAccount(t, n.realm, "acc-1")

	rec, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:              domain.AdjustmentTypeCorrection,
			Asset:             "USD",
			RealizedPnl:       "099",
			AverageEntryPrice: "088",
			Balance:           &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "10"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}
	// The public outcome and balance reflect the engine values verbatim, even
	// when they differ from the submitted value.
	if rec.Accepted == nil ||
		rec.Accepted.RealizedPnlResult != "99" ||
		rec.Accepted.RealizedPnlDelta != "99" {
		t.Fatalf("accepted outcome = %+v, want engine result/delta 99", rec.Accepted)
	}
	if len(probe.records) != 1 {
		t.Fatalf("recorded persistence calls = %d, want 1", len(probe.records))
	}
	combined := probe.records[0]
	if combined.Adjustment.Accepted == nil || combined.Adjustment.Accepted.RealizedPnlResult != "99" {
		t.Fatalf("combined adjustment upsert = %+v, want engine realized_pnl 99", combined.Adjustment.Accepted)
	}
	stored, ok, err := n.realm.GetBalance(ctx, "acc-1", "USD")
	if err != nil {
		t.Fatalf("GetBalance(combined): %v", err)
	}
	if !ok || stored.RealizedPnl != "99" {
		t.Fatalf("combined stored balance = %+v ok=%v, want engine realized_pnl 99", stored, ok)
	}

	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		RealizedPnlDelta:  "5.25",
		RealizedPnlResult: "5.25",
	}
	balance, err := n.SetBalanceRealizedPnl(ctx, NewMutationKey(), "acc-1", "JPY", "5.25", domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("SetBalanceRealizedPnl(create): %v", err)
	}
	if balance.RealizedPnl != "5.25" {
		t.Fatalf("created realized pnl = %q, want 5.25", balance.RealizedPnl)
	}
	created, ok, err := n.realm.GetBalance(ctx, "acc-1", "JPY")
	if err != nil {
		t.Fatalf("GetBalance(created): %v", err)
	}
	if !ok || created.RealizedPnl != "5.25" {
		t.Fatalf("created balance = %+v ok=%v, want realized_pnl 5.25", created, ok)
	}

	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		RealizedPnlDelta:  "-5.25",
		RealizedPnlResult: "0",
	}
	balance, err = n.SetBalanceRealizedPnl(ctx, NewMutationKey(), "acc-1", "JPY", "0", domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("SetBalanceRealizedPnl(zero): %v", err)
	}
	if balance.RealizedPnl != "0" {
		t.Fatalf("zero realized pnl = %q, want 0", balance.RealizedPnl)
	}
	if _, ok, err := n.realm.GetBalance(ctx, "acc-1", "JPY"); err != nil || ok {
		t.Fatalf("GetBalance(deleted) = ok %v err %v, want no balance row", ok, err)
	}
	if len(eng.adjustmentCalls) != 3 {
		t.Fatalf("engine adjustment calls = %+v, want all three adjustments", eng.adjustmentCalls)
	}
	if len(probe.records) != 3 {
		t.Fatalf("recorded persistence calls = %d, want combined/create/delete", len(probe.records))
	}
	if probe.records[1].Adjustment.Accepted == nil || probe.records[1].Adjustment.Accepted.RealizedPnlResult != "5.25" {
		t.Fatalf("realized-only create persistence = %+v, want accepted realized P&L result 5.25", probe.records[1])
	}
	if probe.records[2].Adjustment.Accepted == nil || probe.records[2].Adjustment.Accepted.RealizedPnlResult != "0" {
		t.Fatalf("realized-only delete persistence = %+v, want engine-driven delete", probe.records[2])
	}
}

// An empty per-request result records nothing even with requested realized P&L.
func TestLocalNode_ApplyAdjustmentNoEngineChangePersistsNothing(t *testing.T) {
	t.Parallel()
	var probe *accountAdjustmentRecordProbeRealm
	st := newRealmWrapStore(newMemoryStore("node.db"), func(r store.RealmStore) store.RealmStore {
		probe = &accountAdjustmentRecordProbeRealm{RealmStore: r}
		return probe
	})
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := newFakeEngine()
	eng.adjustmentNoop = true
	n := newTestNodeWithStore(t, st, eng, failOnFatal(t))
	seedTestAccount(t, n.realm, "acc-1")

	_, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:        domain.AdjustmentTypeCorrection,
			Asset:       "USD",
			RealizedPnl: "-12.50",
			Balance:     &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "0"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrNoChange) {
		t.Fatalf("ApplyAdjustment(no engine outcome) = %v, want ErrNoChange", err)
	}
	if len(probe.records) != 0 {
		t.Fatalf("no-outcome adjustment persisted %+v, want nothing", probe.records)
	}

	// The same empty result without requested realized P&L also records nothing.
	before := len(probe.records)
	_, err = n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeCorrection,
			Asset:   "USD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrNoChange) {
		t.Fatalf("pure no-op error = %v, want ErrNoChange", err)
	}
	if len(probe.records) != before {
		t.Fatalf("pure no-op recorded %d extra persistence calls, want 0",
			len(probe.records)-before)
	}
}

type deleteCurrencyRealm struct {
	store.RealmStore
	afterRead func()
}

func (r *deleteCurrencyRealm) GetAsset(ctx context.Context, code string) (domain.Asset, bool, error) {
	a, ok, err := r.RealmStore.GetAsset(ctx, code)
	if code == "EUR" && r.afterRead != nil {
		f := r.afterRead
		r.afterRead = nil
		f()
	}
	return a, ok, err
}

func TestAdjustmentDeletedCurrency(t *testing.T) {
	ctx := t.Context()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	n.realm = &deleteCurrencyRealm{RealmStore: st, afterRead: func() {
		if err := n.DeleteAsset(ctx, NewMutationKey(), "EUR", false, testCaller); err != nil {
			t.Fatal(err)
		}
	}}
	_, err := n.ApplyAdjustment(ctx, NewMutationKey(), "desk", "", domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "NEW", ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "EUR", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "1"}}}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrAssetMissing) || !strings.Contains(err.Error(), "EUR") || len(eng.adjustmentCalls) != 0 {
		t.Fatalf("deleted currency: %v calls %v", err, eng.adjustmentCalls)
	}
	if _, ok, err := st.GetAsset(ctx, "NEW"); err != nil || !ok {
		t.Fatalf("base asset %v %v", ok, err)
	}
	if _, ok, err := st.GetAccount(ctx, "desk"); err != nil || !ok {
		t.Fatalf("account %v %v", ok, err)
	}
	if rows, err := st.ListAdjustments(ctx, "desk", "", 10); err != nil || len(rows) != 0 {
		t.Fatalf("history %v %v", rows, err)
	}
	audit, err := st.ListAudit(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	var account, asset bool
	for _, row := range audit {
		if row.Action == domain.AuditActionAdjustment {
			t.Fatal("adjustment audited")
		}
		if row.Action == domain.AuditActionCreateAsset && row.Asset == "NEW" {
			asset = true
		}
		if row.Action == domain.AuditActionCreateAccount && row.Account == "desk" {
			account = true
		}
	}
	if !account || !asset {
		t.Fatalf("missing registration audit: %+v", audit)
	}
}

func TestAdjustmentProceedsLane(t *testing.T) {
	for _, kind := range []string{"alias", "zero", "omitted", "mixed", "no entry", "average absolute", "average delta"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			eng := newFakeEngine()
			var fatal error
			st := newMemoryStore("node.db")
			if err := st.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			n := newTestNodeWithStore(t, st, eng, func(err error) { fatal = err })
			seedTestAccount(t, n.realm, "desk")
			req := domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "AAPL", ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "USD", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"}}}
			eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{}
			if !strings.HasPrefix(kind, "average") {
				storetest.PutProceeds(t, n.realm, "desk", domain.Balance{Available: "-2"})
			}
			switch kind {
			case "alias":
				eng.resolverMu.Lock()
				eng.assetResolverIDs["USD"] = eng.assetResolverIDs["AAPL"]
				eng.resolverMu.Unlock()
			case "zero":
				eng.adjustmentAccepted.ShortProceeds = []domain.ShortProceedsOutcome{{Currency: "USD", Delta: "0", Absolute: "7"}}
			case "mixed":
				req.Balance = &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"}
				eng.adjustmentAccepted.BalanceDelta = "0"
				eng.adjustmentAccepted.BalanceResult = "-2"
			case "no entry":
				eng.adjustmentBatchResults = []engine.AdjustmentResult{}
			case "average absolute", "average delta":
				req.AverageEntryPrice = "5"
				eng.adjustmentAccepted.ShortProceeds = []domain.ShortProceedsOutcome{{Currency: "USD", Delta: "0", Absolute: "0"}}
				if kind == "average absolute" {
					req.ShortProceeds.Amount.Mode = domain.AdjustmentModeAbsolute
				}
			}
			want := *eng.adjustmentAccepted
			want.ShortProceeds = slices.Clone(want.ShortProceeds)
			before, err := n.realm.ListAudit(ctx, 20)
			if err != nil {
				t.Fatal(err)
			}
			rec, err := n.ApplyAdjustment(ctx, NewMutationKey(), "desk", "", req, domain.MissingAccountReject, testCaller, domain.MissingAssetReject)
			switch kind {
			case "alias":
				if !errors.Is(err, domain.ErrInvalid) || len(eng.adjustmentCalls) != 0 {
					t.Fatalf("resolved alias: %v calls %v", err, eng.adjustmentCalls)
				}
				if rows, e := n.realm.ListAdjustments(ctx, "desk", "", 10); e != nil || len(rows) != 0 {
					t.Fatalf("history %v %v", rows, e)
				}
				if rows, e := n.realm.ListAudit(ctx, 20); e != nil || !reflect.DeepEqual(before, rows) {
					t.Fatalf("audit changed %v %v", rows, e)
				}
			case "omitted", "mixed":
				if err == nil || !strings.Contains(err.Error(), "missing short proceeds outcome") {
					t.Fatalf("accepted missing proceeds movement: %+v %v", rec, err)
				}
			case "no entry":
				if err == nil || fatal == nil || !strings.Contains(err.Error(), "adjustment result count 0") {
					t.Fatalf("missing outcome: %v fatal %v", err, fatal)
				}
			default:
				if err != nil || rec.Accepted == nil || !reflect.DeepEqual(rec.Accepted, &want) {
					t.Fatalf("accepted proceeds: got %+v want %+v: %v", rec.Accepted, want, err)
				}
			}
			if !strings.HasPrefix(kind, "average") {
				b := storetest.CheckProceeds(t, n.realm, "desk", storetest.ProceedsPair())
				if b.Available != "-2" {
					t.Fatalf("available %s", b.Available)
				}
			}
		})
	}
}

func TestLocalNode_ApplyAdjustmentBoundsResultCount(t *testing.T) {
	delta := &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "1"}
	for _, tc := range []struct {
		name         string
		kind         domain.AdjustmentType
		count        int
		bounds       *domain.AdjustmentBounds
		balance      *domain.AdjustmentAmount
		wantNoChange bool
	}{
		{name: "empty", kind: domain.AdjustmentTypeCorrection, wantNoChange: true},
		{name: "bounds", kind: domain.AdjustmentTypeCorrection, bounds: &domain.AdjustmentBounds{Lower: "0"}, wantNoChange: true},
		{name: "bounds/2", kind: domain.AdjustmentTypeCorrection, bounds: &domain.AdjustmentBounds{Lower: "0"}, count: 2, wantNoChange: false},
		{name: "mixed", kind: domain.AdjustmentTypeCorrection, bounds: &domain.AdjustmentBounds{Lower: "0"}, balance: delta, wantNoChange: false},
		{name: "deposit/0", kind: domain.AdjustmentTypeDeposit, balance: delta, wantNoChange: false},
		{name: "deposit/2", kind: domain.AdjustmentTypeDeposit, balance: delta, count: 2, wantNoChange: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng := newFakeEngine()
			eng.adjustmentBatchResults = make([]engine.AdjustmentResult, tc.count)
			st := newMemoryStore("node.db")
			if err := st.Migrate(t.Context()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			var fatal error
			n := newTestNodeWithStore(t, st, eng, func(err error) { fatal = err })
			seedTestAccount(t, n.realm, "acc-1")
			req := domain.AdjustmentRequest{
				Type: tc.kind, Asset: "USD",
				BalanceBounds: tc.bounds, Balance: tc.balance,
			}
			_, err := n.ApplyAdjustment(t.Context(), NewMutationKey(), "acc-1", "", req,
				domain.MissingAccountReject, testCaller, domain.MissingAssetCreate)
			if tc.wantNoChange {
				if !errors.Is(err, domain.ErrNoChange) || fatal != nil {
					t.Fatalf("no values: error %v, fatal %v, want ErrNoChange without fatal", err, fatal)
				}
				return
			}
			want := fmt.Sprintf("adjustment result count %d, want 1", tc.count)
			if err == nil || errors.Is(err, domain.ErrNoChange) || !strings.Contains(err.Error(), want) ||
				fatal == nil || !strings.Contains(fatal.Error(), want) {
				t.Fatalf("wrong result count: error %v, fatal %v, want %q", err, fatal, want)
			}
		})
	}
}

func TestLocalNode_ApplyAdjustmentStoreFailureFatalsWithoutCompensation(t *testing.T) {
	t.Parallel()
	storeErr := errors.New("record adjustment failed")
	st := newRealmWrapStore(newMemoryStore("node.db"), func(r store.RealmStore) store.RealmStore {
		return &failAccountAdjustmentRecordRealm{RealmStore: r, err: storeErr}
	})
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		BalanceDelta:  "5",
		BalanceResult: "15",
	}
	var fatalErr error
	n := newTestNodeWithStore(t, st, eng, func(err error) {
		fatalErr = err
	})
	seedTestAccount(t, n.realm, "acc-1")
	if err := n.realm.UpsertBalance(ctx, domain.Balance{
		Account: "acc-1", Asset: "USD", Available: "10", AverageEntryPrice: "42",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	_, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:              domain.AdjustmentTypeDeposit,
			Asset:             "USD",
			AverageEntryPrice: "99",
			Balance:           &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "5"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, storeErr) {
		t.Fatalf("ApplyAdjustment error = %v, want store failure", err)
	}
	if !errors.Is(err, asyncengine.ErrChainRetryUnsafe) {
		t.Fatalf("ApplyAdjustment error = %v, want retry-unsafe marker", err)
	}
	if len(eng.adjustmentCalls) != 1 {
		t.Fatalf("engine adjustment calls = %+v, want only the requested apply", eng.adjustmentCalls)
	}
	if !errors.Is(fatalErr, storeErr) {
		t.Fatalf("fatal adjustment persistence error: got %v, want %v", fatalErr, storeErr)
	}
	msg := fatalErr.Error()
	if !strings.Contains(msg, `operation="record account adjustment"`) ||
		!strings.Contains(msg, "account=acc-1") ||
		!strings.Contains(msg, "record adjustment failed") {
		t.Fatalf("fatal error = %q, want operation and cause", msg)
	}
}

func TestLocalNode_ApplyAdjustmentRecoveredPersistencePanicFatals(t *testing.T) {
	t.Parallel()
	cause := errors.New("record adjustment panicked")
	st := newRealmWrapStore(
		newMemoryStore("node.db"),
		func(realm store.RealmStore) store.RealmStore {
			return &panicAccountAdjustmentRecordRealm{
				RealmStore: realm,
				err:        cause,
			}
		},
	)
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		BalanceDelta:  "5",
		BalanceResult: "15",
	}
	var fatalErr error
	n := newTestNodeWithStore(
		t,
		st,
		eng,
		func(err error) { fatalErr = err },
	)
	seedTestAccount(t, n.realm, "acc-1")
	if err := n.realm.UpsertBalance(ctx, domain.Balance{
		Account: "acc-1", Asset: "USD", Available: "10",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	_, err := n.ApplyAdjustment(
		ctx, NewMutationKey(),
		"acc-1",
		domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:  domain.AdjustmentTypeDeposit,
			Asset: "USD",
			Balance: &domain.AdjustmentAmount{
				Mode: domain.AdjustmentModeDelta, Value: "5",
			},
		},
		domain.MissingAccountCreate,
		testCaller, domain.MissingAssetCreate,
	)
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), cause.Error()) {
		t.Fatalf("ApplyAdjustment = %v, want panic cause", err)
	}
	if !errors.Is(err, asyncengine.ErrChainRetryUnsafe) {
		t.Fatalf("ApplyAdjustment = %v, want retry-unsafe marker", err)
	}
	if fatalErr == nil ||
		!errors.Is(fatalErr, cause) ||
		!strings.Contains(fatalErr.Error(), "post-engine persistence failure") {
		t.Fatalf("fatal error = %v, want post-engine persistence failure", fatalErr)
	}
}

// TestLocalNode_ApplyAdjustmentGeneratesExternalIDWhenAbsent covers the
// absent-id path: a zero id lets the store mint one.
func TestLocalNode_ApplyAdjustmentGeneratesExternalIDWhenAbsent(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{BalanceDelta: "100", BalanceResult: "100"}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	rec, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""), domain.AdjustmentRequest{
		Type:  domain.AdjustmentTypeDeposit,
		Asset: "USD",
		Balance: &domain.AdjustmentAmount{
			Mode: domain.AdjustmentModeDelta, Value: "100",
		},
	}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}
	if rec.ExternalID.IsZero() {
		t.Fatalf("record id is zero, want a generated id")
	}
}

// TestLocalNode_ApplyAdjustmentRejectedIsRecorded checks that a policy reject
// (e.g. a SpotFunds P&L kill-switch) on an existing account persists the rejected attempt
// to the adjustment history and the audit log, leaving balances untouched.
func TestLocalNode_ApplyAdjustmentRejectedIsRecorded(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentReject = &domain.AdjustmentOutcomeRejected{
		Code:   "spot_funds_pnl_bounds_kill_switch",
		Policy: "spot_funds_pnl_bounds_kill_switch",
		Reason: "upper bound exceeded",
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	rec, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeDeposit,
			Asset:   "USD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "100"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}
	if rec.Accepted != nil || rec.Rejected == nil {
		t.Fatalf("record = %+v, want rejected", rec)
	}

	records, err := st.ListAdjustments(ctx, "acc-1", "", 10)
	if err != nil {
		t.Fatalf("ListAdjustments: %v", err)
	}
	if len(records) != 1 || records[0].Rejected == nil {
		t.Fatalf("stored adjustments = %+v, want one rejected record", records)
	}

	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionAdjustment},
		Account: "acc-1",
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 1 || !strings.Contains(rows[0].Detail.Text, "rejected") {
		t.Fatalf("audit rows = %+v, want one rejected adjustment", rows)
	}

	if _, ok, err := st.GetBalance(ctx, "acc-1", "USD"); err != nil || ok {
		t.Fatalf("GetBalance after reject = ok %v err %v, want no balance row", ok, err)
	}
}

// TestLocalNode_ApplyAdjustmentAutoCreatesUnknownAccount checks that an
// adjustment to a non-existent account auto-creates it in the default group (no
// group assigned), so the engine resolves it and applies the adjustment, and
// the creation is audited.
func TestLocalNode_ApplyAdjustmentAutoCreatesUnknownAccount(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	// Enforce the resolver so an adjustment to an unknown account would error
	// unless the auto-create publishes the account before the lane starts.
	eng.enforceResolver = true
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{BalanceDelta: "100", BalanceResult: "100"}
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	rec, err := n.ApplyAdjustment(ctx, NewMutationKey(), "fresh", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeDeposit,
			Asset:   "USD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "100"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}
	if rec.Accepted == nil || rec.Rejected != nil {
		t.Fatalf("record = %+v, want accepted", rec)
	}

	account, ok, err := st.GetAccount(ctx, "fresh")
	if err != nil || !ok {
		t.Fatalf("GetAccount(fresh) = ok %v err %v, want auto-created", ok, err)
	}
	if account.GroupCode != "" {
		t.Fatalf("auto-created account group = %q, want default (empty)", account.GroupCode)
	}

	records, err := st.ListAdjustments(ctx, "fresh", "", 10)
	if err != nil {
		t.Fatalf("ListAdjustments: %v", err)
	}
	if len(records) != 1 || records[0].Accepted == nil {
		t.Fatalf("stored adjustments = %+v, want one accepted record", records)
	}

	createRows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionCreateAccount},
		Account: "fresh",
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered(create): %v", err)
	}
	if len(createRows) != 1 {
		t.Fatalf("create-account audit rows = %+v, want one", createRows)
	}
}

// TestLocalNode_ApplyAdjustmentAutoCreateThenReject checks that a rejected
// adjustment to a non-existent account still auto-creates the account and
// records the rejected attempt in both history and audit.
func TestLocalNode_ApplyAdjustmentAutoCreateThenReject(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.enforceResolver = true
	eng.adjustmentReject = &domain.AdjustmentOutcomeRejected{
		Code:   "spot_funds_pnl_bounds_kill_switch",
		Policy: "spot_funds_pnl_bounds_kill_switch",
		Reason: "upper bound exceeded",
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	rec, err := n.ApplyAdjustment(ctx, NewMutationKey(), "fresh", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeDeposit,
			Asset:   "USD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "100"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}
	if rec.Accepted != nil || rec.Rejected == nil {
		t.Fatalf("record = %+v, want rejected", rec)
	}

	if _, ok, err := st.GetAccount(ctx, "fresh"); err != nil || !ok {
		t.Fatalf("GetAccount(fresh) = ok %v err %v, want auto-created", ok, err)
	}
	records, err := st.ListAdjustments(ctx, "fresh", "", 10)
	if err != nil {
		t.Fatalf("ListAdjustments: %v", err)
	}
	if len(records) != 1 || records[0].Rejected == nil {
		t.Fatalf("stored adjustments = %+v, want one rejected record", records)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionAdjustment},
		Account: "fresh",
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 1 || !strings.Contains(rows[0].Detail.Text, "rejected") {
		t.Fatalf("audit rows = %+v, want one rejected adjustment", rows)
	}
}

// TestLocalNode_ApplyAdjustmentRejectsMalformedAccountID checks that a malformed
// account id is rejected with domain.ErrInvalid and no account is auto-created.
func TestLocalNode_ApplyAdjustmentRejectsMalformedAccountID(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.enforceResolver = true
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	bad := domain.AccountID("bad-id ")
	_, err := n.ApplyAdjustment(ctx, NewMutationKey(), bad, domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeDeposit,
			Asset:   "GOLD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "100"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ApplyAdjustment(malformed) = %v, want ErrInvalid", err)
	}
	if _, ok, err := st.GetAccount(ctx, bad); err != nil || ok {
		t.Fatalf("GetAccount(malformed) = ok %v err %v, want absent", ok, err)
	}
	if _, ok, err := st.GetAsset(ctx, "GOLD"); err != nil || ok {
		t.Fatalf("GetAsset(GOLD) = ok %v err %v, want no asset side effect", ok, err)
	}
}

// TestLocalNode_ApplyAdjustmentAutoCreatesUnknownAsset checks that an adjustment
// referencing a non-existent asset auto-creates it in the auto-created class, so
// the engine resolves it and applies the adjustment, and the creation is
// audited with the originating operation.
func TestLocalNode_ApplyAdjustmentAutoCreatesUnknownAsset(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{BalanceDelta: "100", BalanceResult: "100"}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	rec, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeDeposit,
			Asset:   "GOLD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "100"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}
	if rec.Accepted == nil || rec.Rejected != nil {
		t.Fatalf("record = %+v, want accepted", rec)
	}

	asset, ok, err := st.GetAsset(ctx, "GOLD")
	if err != nil || !ok {
		t.Fatalf("GetAsset(GOLD) = ok %v err %v, want auto-created", ok, err)
	}
	if asset.Title != "" || asset.AssetClass != autoCreatedAssetClassCode {
		t.Fatalf("auto-created asset = %+v, want empty title and %q class", asset,
			autoCreatedAssetClassCode)
	}

	createRows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionCreateAsset},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered(create asset): %v", err)
	}
	if len(createRows) != 1 ||
		createRows[0].Asset != "GOLD" ||
		!strings.Contains(createRows[0].Detail.Text, "Asset GOLD created on request by adjustment") {
		t.Fatalf("create-asset audit rows = %+v, want one for GOLD", createRows)
	}
}

// TestLocalNode_ApplyAdjustmentAutoCreateAssetThenReject checks that a rejected
// adjustment to a non-existent asset still auto-creates the asset and records
// the rejected attempt in both history and audit.
func TestLocalNode_ApplyAdjustmentAutoCreateAssetThenReject(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentReject = &domain.AdjustmentOutcomeRejected{
		Code:   "spot_funds_pnl_bounds_kill_switch",
		Policy: "spot_funds_pnl_bounds_kill_switch",
		Reason: "upper bound exceeded",
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	rec, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeDeposit,
			Asset:   "GOLD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "100"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}
	if rec.Accepted != nil || rec.Rejected == nil {
		t.Fatalf("record = %+v, want rejected", rec)
	}

	asset, ok, err := st.GetAsset(ctx, "GOLD")
	if err != nil || !ok {
		t.Fatalf("GetAsset(GOLD) = ok %v err %v, want auto-created", ok, err)
	}
	if asset.AssetClass != autoCreatedAssetClassCode {
		t.Fatalf("auto-created asset class = %q, want %q", asset.AssetClass,
			autoCreatedAssetClassCode)
	}
	records, err := st.ListAdjustments(ctx, "acc-1", "", 10)
	if err != nil {
		t.Fatalf("ListAdjustments: %v", err)
	}
	if len(records) != 1 || records[0].Rejected == nil {
		t.Fatalf("stored adjustments = %+v, want one rejected record", records)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionAdjustment},
		Account: "acc-1",
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 1 || !strings.Contains(rows[0].Detail.Text, "rejected") {
		t.Fatalf("audit rows = %+v, want one rejected adjustment", rows)
	}
}

// TestLocalNode_ApplyAdjustmentRejectsMalformedAsset checks that a malformed
// asset id is rejected with domain.ErrInvalid and no asset is auto-created.
func TestLocalNode_ApplyAdjustmentRejectsMalformedAsset(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	bad := "US D"
	_, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeDeposit,
			Asset:   bad,
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "100"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ApplyAdjustment(malformed asset) = %v, want ErrInvalid", err)
	}
	if _, ok, err := st.GetAsset(ctx, bad); err != nil || ok {
		t.Fatalf("GetAsset(malformed) = ok %v err %v, want absent", ok, err)
	}
}

// The synthetic delta makes accumulation yield 97 instead of the reported 99.
func TestLocalNode_ApplyAdjustmentPersistsEngineRealizedPnlSyntheticDelta(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		BalanceDelta:      "5",
		BalanceResult:     "10",
		RealizedPnlDelta:  "99",
		RealizedPnlResult: "99",
		AverageEntryPrice: "88",
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account: "acc-1", Asset: "USD", Available: "5", RealizedPnl: "-2",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	rec, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:              domain.AdjustmentTypeCorrection,
			Asset:             "USD",
			AverageEntryPrice: "088",
			RealizedPnl:       "099",
			Balance:           &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "10"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}
	if rec.Accepted == nil {
		t.Fatalf("record = %+v, want accepted", rec)
	}
	if rec.Accepted.RealizedPnlResult != "99" {
		t.Fatalf("realized pnl result = %q, want engine 99",
			rec.Accepted.RealizedPnlResult)
	}
	if rec.Accepted.RealizedPnlDelta != "99" {
		t.Fatalf("realized pnl delta = %q, want engine 99",
			rec.Accepted.RealizedPnlDelta)
	}
	stored, ok, err := st.GetBalance(ctx, "acc-1", "USD")
	if err != nil || !ok {
		t.Fatalf("GetBalance: ok=%v err=%v", ok, err)
	}
	if stored.RealizedPnl != "99" || stored.Available != "10" ||
		stored.AverageEntryPrice != "88" {
		t.Fatalf("stored balance = %+v, want engine realized_pnl 99 average 88 available 10", stored)
	}
}

// TestLocalNode_ApplyAdjustmentPersistsEngineRealizedPnlAbsolute checks that
// Officer persists the engine absolute and records its signed delta.
func TestLocalNode_ApplyAdjustmentPersistsEngineRealizedPnlAbsolute(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{
		BalanceDelta:      "5",
		BalanceResult:     "10",
		RealizedPnlDelta:  "92",
		RealizedPnlResult: "99",
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account: "acc-1", Asset: "USD", Available: "5", RealizedPnl: "7",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	rec, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:        domain.AdjustmentTypeCorrection,
			Asset:       "USD",
			Balance:     &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "10"},
			RealizedPnl: "099",
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}
	if rec.Accepted == nil {
		t.Fatalf("record = %+v, want accepted", rec)
	}
	if rec.Accepted.RealizedPnlResult != "99" {
		t.Fatalf("realized pnl result = %q, want engine 99",
			rec.Accepted.RealizedPnlResult)
	}
	if rec.Accepted.RealizedPnlDelta != "92" {
		t.Fatalf("realized pnl delta = %q, want engine delta 92", rec.Accepted.RealizedPnlDelta)
	}
	stored, ok, err := st.GetBalance(ctx, "acc-1", "USD")
	if err != nil || !ok {
		t.Fatalf("GetBalance: ok=%v err=%v", ok, err)
	}
	if stored.RealizedPnl != "99" {
		t.Fatalf("stored realized pnl = %q, want engine 99", stored.RealizedPnl)
	}
}

// TestLocalNode_ApplyAdjustmentRejectsEmptyAssetOnRealizedPnlOnly checks that a
// realized-pnl-only adjustment rejects an empty asset with domain.ErrInvalid
// and persists nothing, preserving the balance-row key invariant.
func TestLocalNode_ApplyAdjustmentRejectsEmptyAssetOnRealizedPnlOnly(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	_, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "", RealizedPnl: "10"}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ApplyAdjustment(empty asset) = %v, want ErrInvalid", err)
	}
	if len(eng.adjustmentCalls) != 0 {
		t.Fatalf("engine adjustment calls = %+v, want none", eng.adjustmentCalls)
	}
	records, err := st.ListAdjustments(ctx, "acc-1", "", 10)
	if err != nil {
		t.Fatalf("ListAdjustments: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("stored adjustments = %+v, want none", records)
	}
	balances, err := st.ListBalances(ctx, "acc-1", "")
	if err != nil {
		t.Fatalf("ListBalances: %v", err)
	}
	if len(balances) != 0 {
		t.Fatalf("balances = %+v, want no row for empty asset", balances)
	}
}

// An out-of-bounds force-set trips the account kill-switch in the engine while
// the adjustment commits. The store must show the account blocked when the call
// returns; deferring to a later fill would leave it reading as tradable.
func TestLocalNode_ApplyAdjustmentMirrorsEngineAccountBlock(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentBatchResults = []engine.AdjustmentResult{{
		Accepted: &domain.AdjustmentOutcomeAccepted{RealizedPnlDelta: "-500", RealizedPnlResult: "-500"},
		AccountBlocks: []domain.AccountBlock{{
			Account: "acc-1",
			Policy:  domain.PolicySpotFundsPnlBoundsKillSwitch,
			Code:    domain.RejectCodePnlKillSwitchTriggered,
			Reason:  "realized pnl below bound",
			Details: "bound=-100",
		}},
	}}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	if _, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "USD", RealizedPnl: "-500"},
		domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}

	account, ok, err := st.GetAccount(ctx, "acc-1")
	if err != nil || !ok {
		t.Fatalf("GetAccount = ok %v, err %v; want present", ok, err)
	}
	if !account.Blocked {
		t.Fatalf("account = %+v, want blocked by the engine kill-switch", account)
	}
	if !strings.Contains(account.BlockReason, "realized pnl below bound") {
		t.Fatalf("block reason = %q, want the engine reason", account.BlockReason)
	}
	if account.BlockPolicy != domain.PolicySpotFundsPnlBoundsKillSwitch ||
		account.BlockCode != domain.RejectCodePnlKillSwitchTriggered ||
		account.BlockDetails != "bound=-100" {
		t.Fatalf("typed adjustment block = %+v, want full engine cause", account)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionBlock},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered(block): %v", err)
	}
	if len(rows) != 1 || rows[0].Account != "acc-1" {
		t.Fatalf("block audit rows = %+v, want one naming acc-1", rows)
	}
}

// A block reported with no accepted or rejected outcome still has to land: the
// engine has already applied it, so ErrNoChange must not swallow it.
func TestLocalNode_ApplyAdjustmentMirrorsBlockWithoutOutcome(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentBatchResults = []engine.AdjustmentResult{{
		AccountBlocks: []domain.AccountBlock{{
			Account: "acc-1",
			Policy:  domain.PolicySpotFundsPnlBoundsKillSwitch,
			Code:    domain.RejectCodePnlKillSwitchTriggered,
			Reason:  "realized pnl below bound",
		}},
	}}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	_, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "USD", RealizedPnl: "-500"}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrNoChange) {
		t.Fatalf("ApplyAdjustment = %v, want ErrNoChange", err)
	}
	account, ok, err := st.GetAccount(ctx, "acc-1")
	if err != nil || !ok {
		t.Fatalf("GetAccount = ok %v, err %v; want present", ok, err)
	}
	if !account.Blocked {
		t.Fatalf("account = %+v, want blocked despite the no-change outcome", account)
	}
}

// The common case: an adjustment the engine accepts without tripping any
// kill-switch must leave the account's block state untouched.
func TestLocalNode_ApplyAdjustmentWithoutBlocksLeavesBlockState(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{BalanceDelta: "100", BalanceResult: "100"}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	if _, err := n.ApplyAdjustment(ctx, NewMutationKey(), "acc-1", domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:    domain.AdjustmentTypeDeposit,
			Asset:   "USD",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "100"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}

	account, ok, err := st.GetAccount(ctx, "acc-1")
	if err != nil || !ok {
		t.Fatalf("GetAccount = ok %v, err %v; want present", ok, err)
	}
	if account.Blocked {
		t.Fatalf("account = %+v, want unblocked", account)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionBlock},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered(block): %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("block audit rows = %+v, want none", rows)
	}
}

func TestFakeAdjustmentValidatesOutcome(t *testing.T) {
	eng := newFakeEngine()
	req := domain.AdjustmentRequest{Asset: "USD", Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "1"}}
	for _, tc := range []struct {
		got  domain.AdjustmentOutcomeAccepted
		want string
	}{
		{domain.AdjustmentOutcomeAccepted{BalanceResult: "1"}, "balance result and delta"},
		{domain.AdjustmentOutcomeAccepted{}, "balance outcome presence"},
	} {
		eng.adjustmentAccepted = &tc.got
		_, _, err := eng.materializeFakeAccountAdjustmentBatch("desk", []domain.AdjustmentRequest{req})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("fake adjustment: %v, want %s", err, tc.want)
		}
	}
}
