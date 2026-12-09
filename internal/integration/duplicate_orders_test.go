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
	"path/filepath"
	"testing"
	"time"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
)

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
	}, domain.MissingAccountCreate, caller); err != nil {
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
		got, err := realm.CountOrderAttempts(ctx, probe, since, until)
		if err != nil || got != want {
			t.Fatalf("count = %d, %v, want %d", got, err, want)
		}
	}
	count(first.At.Add(-time.Hour), time.Now(), 1)
	count(first.At, time.Now(), 0)
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	target, realm = newLocalNodeAt(t, path, build)
	second := submit(draft, true, domain.VerdictReject)
	if len(second.Rejects) != 1 || second.Rejects[0].Code != "duplicate_order" || second.Rejects[0].Scope != "order" || second.Status != domain.OrderStatusRejected || second.ReservedQuantity != "0" {
		t.Fatalf("second = %+v", second)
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
	}, domain.MissingAccountCreate, caller); err != nil {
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
