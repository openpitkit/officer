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
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
)

func TestDuplicateOrderCorruptSetting(t *testing.T) {
	t.Parallel()
	target, realm := newLocalNode(t)
	ctx := systemCtx()
	const key = domain.SettingKeyDuplicateOrders
	for _, raw := range []string{`{"enabled":true,"threshold":1,"windowMs":1000}`, "{"} {
		if err := realm.SetSetting(ctx, key, raw); err != nil {
			t.Fatal(err)
		}
		_, err := target.ListLimits(ctx, "")
		requireInternalError(t, "ListLimits with corrupt "+raw, err)
		for cause := err; cause != nil; cause = errors.Unwrap(cause) {
			if domain.IsSentinel(cause) {
				t.Fatalf("corrupt setting exposed domain sentinel %v", cause)
			}
		}
		if got, ok, err := realm.GetSetting(ctx, key); err != nil || !ok || got != raw {
			t.Errorf("corrupt setting changed on read: %q, %v, %v", got, ok, err)
		}
	}
}

type attemptStore struct {
	store.Store
	realm attemptRealm
}

func (s *attemptStore) ForRealm(ctx context.Context, id domain.RealmID) (store.RealmStore, error) {
	realm, err := s.Store.ForRealm(ctx, id)
	if err != nil {
		return nil, err
	}
	s.realm.RealmStore = realm
	return &s.realm, nil
}

type attemptRealm struct {
	store.RealmStore
	since, through time.Time
}

func (r *attemptRealm) CountOrderAttempts(
	ctx context.Context, probe domain.OrderProbe, since, through time.Time, limit int,
) (int, error) {
	r.since, r.through = since, through
	return r.RealmStore.CountOrderAttempts(ctx, probe, since, through, limit)
}

func TestDuplicateOrders(t *testing.T) {
	t.Parallel()
	ctx, caller := systemCtx(), auth.SystemCaller()
	path := filepath.Join(t.TempDir(), "orders.db")
	build := engine.NewOpenPitEngineBuildFunc()
	target, realm := newLocalNodeAt(t, path, build)
	draft := domain.Order{Account: "desk", BaseAsset: "BTC", QuoteAsset: "USD", Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100"}
	if _, err := target.ApplyAdjustment(ctx, node.NewMutationKey(), draft.Account, "deposit", domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeDeposit, Asset: "USD",
		Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "1000"},
	}, domain.MissingAccountCreate, caller, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	submit := func(o domain.Order, immediate bool, want domain.Verdict) node.OrderOutcome {
		t.Helper()
		var outcome node.OrderOutcome
		var err error
		if immediate {
			outcome, _, err = target.SubmitImmediate(ctx, node.NewMutationKey(), o, domain.MissingAccountReject, caller, nil)
		} else {
			outcome, err = target.SubmitOrder(ctx, node.NewMutationKey(), o, domain.MissingAccountReject, caller, nil)
		}
		if err != nil || outcome.Verdict != want {
			t.Fatalf("submit: %+v, %v, want %s", outcome, err, want)
		}
		return outcome
	}
	set := func(value string) {
		t.Helper()
		if err := target.SetSetting(ctx, node.NewMutationKey(), domain.SettingKeyDuplicateOrders, value, caller); err != nil {
			t.Fatal(err)
		}
	}
	first := submit(draft, false, domain.VerdictAccept)
	set(`{"enabled":true,"threshold":2,"windowMs":180000}`)
	draft.Price = "100.00"
	draft.AmountValue = "1.0"
	probe := domain.OrderProbe{Account: draft.Account, BaseAsset: draft.BaseAsset, QuoteAsset: draft.QuoteAsset, Side: draft.Side, AmountKind: draft.AmountKind, AmountValue: "1", Price: "100"}
	for range 2 {
		check, err := target.CheckOrder(ctx, probe)
		if err != nil || check.Passed || len(check.Rejects) != 1 || check.Rejects[0].Code != "duplicate_order" || check.Rejects[0].Scope != "order" {
			t.Fatalf("check = %+v, %v", check, err)
		}
	}
	count := func(since, until time.Time, want int) {
		t.Helper()
		got, err := realm.CountOrderAttempts(ctx, probe, since, until, 10)
		if err != nil || got != want {
			t.Fatalf("count = %d, %v, want %d", got, err, want)
		}
	}
	count(first.At.Add(-time.Hour), time.Now(), 1)
	count(first.At, time.Now(), 0)
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	st := &attemptStore{Store: openLocalNodeStore(t, path)}
	target, realm = startLocalNode(t, st, build, unexpectedFatalShutdown(t))
	before := time.Now().UTC()
	second := submit(draft, true, domain.VerdictReject)
	after := time.Now().UTC()
	if len(second.Rejects) != 1 || second.Rejects[0].Code != "duplicate_order" || second.Rejects[0].Scope != "order" || second.Status != domain.OrderStatusRejected || second.ReservedQuantity != "0" {
		t.Fatalf("second = %+v", second)
	}
	since, at := st.realm.since, st.realm.through
	if at.Before(before) || at.After(after) {
		t.Errorf("decisionAt %s outside submission interval [%s, %s]", at, before, after)
	}
	details := fmt.Sprintf("threshold=2 windowMs=180000 windowStart=%s decisionAt=%s",
		since.UTC().Format(time.RFC3339Nano), at.UTC().Format(time.RFC3339Nano))
	if got := second.Rejects[0].Details; got != details {
		t.Errorf("rejection details = %q, want count bounds %q", got, details)
	}
	if at.Sub(since) != 3*time.Minute || !first.At.After(since) || first.At.After(at) {
		t.Errorf("invalid count bounds (%s, %s] for first attempt at %s", since, at, first.At)
	}
	events, err := realm.ListOrderEvents(ctx, second.ExternalID)
	if err != nil || len(events) == 0 {
		t.Fatalf("re-read rejection: %v, %v", events, err)
	}
	payload := events[len(events)-1].Payload
	if payload.RejectDetails != details || len(payload.Rejects) != 1 || payload.Rejects[0].Details != details {
		t.Errorf("stored rejection details = %+v, want %q in both copies", payload, details)
	}
	count(first.At.Add(-time.Hour), time.Now(), 2)
	audit, err := realm.ListAudit(ctx, 1)
	if err != nil || len(audit) != 1 || audit[0].RejectCode != "duplicate_order" || audit[0].OrderID != second.ExternalID.String() {
		t.Fatalf("audit = %+v, %v", audit, err)
	}
	set(`{"enabled":true,"threshold":3,"windowMs":180000}`)
	third := submit(draft, false, domain.VerdictReject)
	if len(third.Rejects) != 1 || third.Rejects[0].Code != "duplicate_order" {
		t.Fatalf("third = %+v", third)
	}
	count(first.At.Add(-time.Hour), time.Now(), 3)
	set(`{"enabled":true,"threshold":2,"windowMs":1}`)
	time.Sleep(time.Until(third.At.Add(time.Millisecond)))
	submit(draft, false, domain.VerdictAccept)
	set(`{"enabled":true,"threshold":3,"windowMs":180000}`)
	draft.Price = "99"
	submit(draft, false, domain.VerdictAccept)
	draft.Price = "100"
	draft.AmountKind = domain.OrderAmountKindVolume
	submit(draft, false, domain.VerdictAccept)
	set(`{"enabled":false}`)
	draft.AmountKind = domain.OrderAmountKindQuantity
	submit(draft, false, domain.VerdictAccept)
}

func TestDuplicateOrdersSerializeConcurrentAttempts(t *testing.T) {
	t.Parallel()
	ctx, caller := systemCtx(), auth.SystemCaller()
	target, _ := newLocalNode(t)
	draft := domain.Order{Account: "desk", BaseAsset: "BTC", QuoteAsset: "USD", Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100"}
	if _, err := target.ApplyAdjustment(ctx, node.NewMutationKey(), draft.Account, "deposit", domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeDeposit, Asset: "USD",
		Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "1000"},
	}, domain.MissingAccountCreate, caller, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	if err := target.SetSetting(ctx, node.NewMutationKey(), domain.SettingKeyDuplicateOrders, `{"enabled":true,"threshold":3,"windowMs":180000}`, caller); err != nil {
		t.Fatal(err)
	}
	const attempts = 6
	start := make(chan struct{})
	results := make(chan node.OrderOutcome, attempts)
	for range attempts {
		go func() {
			<-start
			outcome, err := target.SubmitOrder(ctx, node.NewMutationKey(), draft, domain.MissingAccountReject, caller, nil)
			if err != nil {
				t.Error(err)
			}
			results <- outcome
		}()
	}
	close(start)
	accepted := 0
	for range attempts {
		result := <-results
		if result.Verdict == domain.VerdictAccept {
			accepted++
		} else if result.Verdict != domain.VerdictReject || len(result.Rejects) != 1 || result.Rejects[0].Code != "duplicate_order" {
			t.Errorf("unexpected result: %+v", result)
		}
	}
	if accepted != 2 {
		t.Fatalf("accepted %d concurrent attempts, want 2", accepted)
	}
}
