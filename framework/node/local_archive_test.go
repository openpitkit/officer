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
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/store"
)

func TestAccountArchiveHydration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	realm := newMemoryStore("archive.db").realm
	for _, code := range []domain.AccountID{"working", "archived"} {
		if _, err := realm.CreateAccount(ctx, domain.Account{Code: code}); err != nil {
			t.Fatal(err)
		}
		realm.balances[code.String()] = domain.Balance{Account: code, Asset: "USD", Available: "150"}
	}
	realm.positionLimits[domain.LimitKey{}] = domain.LimitPosition{Account: "archived", Asset: "BTC", MaxPosition: "4"}
	if err := realm.SetAccountArchived(ctx, "archived", true, nil); err != nil {
		t.Fatal(err)
	}
	n := &localNode{realm: realm}
	snapshot, _, err := n.loadSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Accounts) != 1 || snapshot.Accounts[0].Code != "working" || len(snapshot.Balances) != 1 ||
		snapshot.Balances[0].Account != "working" || len(snapshot.PositionLimits) != 0 {
		t.Fatalf("unexpected live state: %+v", snapshot)
	}
	if _, err := readOrderAccount(ctx, realm, "archived"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("archived order account: %v", err)
	}
	if err := realm.SetAccountArchived(ctx, "archived", false, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, _, err = n.loadSnapshot(ctx)
	if err != nil || len(snapshot.Accounts) != 2 || len(snapshot.Balances) != 2 || len(snapshot.PositionLimits) != 1 {
		t.Fatalf("return to service: %+v, %v", snapshot, err)
	}
}

func TestArchivedFeeDestinations(t *testing.T) {
	t.Parallel()
	n, realm, connection := newTradingFeeAccountNode(t)
	ctx := context.Background()
	if err := realm.SetAccountArchived(ctx, "first", true, nil); err != nil {
		t.Fatal(err)
	}
	grant := domain.TradingAccess{Connection: connection.ExternalID, Account: "first"}
	if err := n.PutTradingAccess(ctx, NewMutationKey(), grant, true, testCaller); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("implicit grant: %v", err)
	}
	set := func(code domain.AccountID) error {
		return n.SetTradingConnectionFeeAccount(ctx, NewMutationKey(), connection.ExternalID, code, testCaller)
	}
	if err := set("first"); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("explicit destination: %v", err)
	}
	if err := set("fees"); err != nil {
		t.Fatal(err)
	}
	if err := realm.PutTradingAccess(ctx, grant); err != nil {
		t.Fatal(err)
	}
	if err := set(""); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("clear to implicit destination: %v", err)
	}
}

func TestArchiveRechecksUnderGate(t *testing.T) {
	t.Parallel()
	n, realm := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	account, err := realm.CreateAccount(ctx, domain.Account{Code: "desk"})
	if err != nil {
		t.Fatal(err)
	}
	n.realm = &archiveAfterRead{RealmStore: realm, after: func() error {
		if err := realm.SetAccountArchived(ctx, "desk", true, nil); err != nil {
			return err
		}
		return n.audit(ctx, testCaller, store.AccountStatusAudit(account, true))
	}}
	if _, sink, err := n.SetAccountArchived(ctx, NewMutationKey(), "desk", AccountStatusChange{Archived: true}, testCaller); err != nil || sink != nil {
		t.Fatalf("repeated transition under gate: %v %v", sink, err)
	}
	rows, err := realm.ListAudit(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	archives := 0
	for _, row := range rows {
		if row.Account == "desk" && row.Detail.Code == domain.AuditDetailArchiveAccount {
			archives++
		}
	}
	if archives != 1 {
		t.Fatalf("archive audit rows = %d, want 1", archives)
	}
}

func TestArchivedAccountBeforeMissingAsset(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	n, realm := newTestNode(t, newFakeEngine())
	if _, err := realm.CreateAccount(ctx, domain.Account{Code: "desk"}); err != nil {
		t.Fatal(err)
	}
	if err := realm.SetAccountArchived(ctx, "desk", true, nil); err != nil {
		t.Fatal(err)
	}
	key := NewMutationKey()
	if _, _, err := n.PutRateLimit(ctx, key, domain.LimitRate{
		Mode: domain.RuleModeReject, Scope: domain.ScopeAccountAsset, Account: "desk",
		Asset: "NEW", Window: time.Minute, MaxOrders: 1,
	}, domain.LimitWriteAdd, domain.MissingAccountReject, testCaller, domain.MissingAssetReject); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("rate limit: got %v, want conflict", err)
	}
	if _, _, err := n.PutOrderSizeLimit(ctx, key, domain.LimitOrderSize{
		Mode: domain.RuleModeReject, Scope: domain.ScopeAccountUnderlyingAsset, Account: "desk",
		Asset: "NEW", MaxQuantity: "3",
	}, domain.LimitWriteAdd, domain.MissingAccountReject, testCaller, domain.MissingAssetReject); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("order size limit: got %v, want conflict", err)
	}
	if _, _, err := n.PutPositionLimit(ctx, key, domain.LimitPosition{
		Mode: domain.RuleModeReject, Scope: domain.ScopeAccountAsset, Account: "desk",
		Asset: "NEW", MaxPosition: "1",
	}, domain.LimitWriteAdd, domain.MissingAccountReject, testCaller, domain.MissingAssetReject); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("position limit: got %v, want conflict", err)
	}
	if _, err := n.ApplyAdjustment(ctx, key, "desk", "", domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeDeposit, Asset: "NEW",
		Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "10"},
	}, domain.MissingAccountReject, testCaller, domain.MissingAssetReject); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("adjustment: got %v, want conflict", err)
	}
}

func TestArchivedOperations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng := newFakeEngine()
	n, r := newTestNode(t, eng)
	key := NewMutationKey()
	for _, code := range []domain.AccountID{"desk", "live"} {
		if _, err := r.CreateAccount(ctx, domain.Account{Code: code}); err != nil {
			t.Fatal(err)
		}
		if err := r.PutRateLimit(ctx, domain.LimitRate{Scope: domain.ScopeAccount, Account: code, Mode: domain.RuleModeReject, Window: time.Minute, MaxOrders: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.SetAccountArchived(ctx, "desk", true, nil); err != nil {
		t.Fatal(err)
	}
	n.restarting.Store(true)
	if _, _, err := n.SetAccountArchived(ctx, key, "desk", AccountStatusChange{Archived: true}, testCaller); err != nil {
		t.Errorf("no-op took restart gate: %v", err)
	}
	if _, _, err := n.SetAccountArchived(ctx, key, "absent", AccountStatusChange{Archived: true}, testCaller); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing took restart gate: %v", err)
	}
	if _, _, err := n.SetAccountArchived(ctx, key, "live", AccountStatusChange{Archived: true}, domain.Caller{Source: domain.SourceMCP}); !errors.Is(err, domain.ErrLoosening) {
		t.Errorf("authority took restart gate: %v", err)
	}
	n.restarting.Store(false)
	if _, err := n.SetAccountCurrency(ctx, key, "desk", "", testCaller, ""); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("clear currency: %v", err)
	}
	if _, err := n.CheckOrder(ctx, domain.OrderProbe{Account: "desk"}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("dry run: %v", err)
	}
	before := n.currentEngine()
	sink, err := n.DeleteLimit(ctx, key, LimitTarget{Policy: domain.PolicyRateLimit, Scope: domain.ScopeAccount, Mode: domain.RuleModeReject, Account: "desk"}, testCaller)
	if err != nil || sink != nil || before != n.currentEngine() {
		t.Fatalf("archived deletion touched engine: %v %v", sink, err)
	}
	if len(eng.configureCalls) != 0 {
		t.Errorf("archived deletion reconfigured policy %d times", len(eng.configureCalls))
	}
	rates, err := r.ListRateLimits(ctx, "")
	if err != nil || len(rates) != 1 || rates[0].Account != "live" || rates[0].MaxOrders != 1 || rates[0].Window != time.Minute {
		t.Fatalf("surviving rate barrier: %+v %v", rates, err)
	}
	var seed engine.Snapshot
	n.build = fakeBuild(newFakeEngine(), &seed)
	for _, blocked := range []bool{true, false, true} {
		if _, err := n.SetAccountBlocked(ctx, key, "desk", blocked, "risk", domain.MissingAccountReject, testCaller); err != nil {
			t.Fatalf("archived block %t: %v", blocked, err)
		}
		row, _, err := r.GetAccount(ctx, "desk")
		if err != nil || !row.Archived || row.Blocked != blocked {
			t.Fatalf("stored block %+v %v", row, err)
		}
		rows, err := r.ListAudit(ctx, 1)
		want := domain.AuditActionBlock
		if !blocked {
			want = domain.AuditActionUnblock
		}
		if err != nil || len(rows) != 1 || rows[0].Action != want || rows[0].Account != "desk" {
			t.Fatalf("block audit %+v %v", rows, err)
		}
	}
	if _, _, err := n.SetAccountArchived(ctx, key, "desk", AccountStatusChange{Archived: false}, testCaller); err != nil {
		t.Fatal(err)
	}
	for _, a := range seed.Accounts {
		if a.Code == "desk" && a.Blocked && a.BlockReason == "risk" {
			return
		}
	}
	t.Fatalf("block missing from reactivation: %+v", seed.Accounts)
}

type archiveAfterRead struct {
	store.RealmStore
	after func() error
}

func (r *archiveAfterRead) GetAccount(ctx context.Context, code domain.AccountID) (domain.Account, bool, error) {
	a, ok, err := r.RealmStore.GetAccount(ctx, code)
	if err == nil && r.after != nil {
		apply := r.after
		r.after = nil
		err = apply()
	}
	return a, ok, err
}

func TestArchiveBetweenRegistrationAndLane(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng := newFakeEngine()
	eng.enforceResolver = true
	n, realm := newTestNode(t, eng)
	if _, err := realm.CreateAccount(ctx, domain.Account{Code: "desk"}); err != nil {
		t.Fatal(err)
	}
	n.realm = &archiveAfterRead{RealmStore: realm, after: func() error { return realm.SetAccountArchived(ctx, "desk", true, nil) }}
	_, _, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account: "desk", BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100",
	}, domain.MissingAccountReject, testCaller, nil)
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("archive after registration: %v", err)
	}
}

type archiveResetRealm struct{ store.RealmStore }

func (r archiveResetRealm) AccountPnlResetRecorded(context.Context, domain.EngineAccountID, string) (bool, error) {
	return false, nil
}

func (r archiveResetRealm) RecordAccountPnlReset(ctx context.Context, a domain.Account, _ string, entry store.AuditEntry) error {
	if err := r.SetAccountPnl(ctx, a.Code, "0", ""); err != nil {
		return err
	}
	return r.AppendAudit(ctx, entry)
}

type archiveMutationRealm struct {
	archiveResetRealm
	checkLocked func(string)
	afterWrite  string
}

func (r *archiveMutationRealm) SetAccountBlocked(ctx context.Context, code domain.AccountID, blocked bool, reason string) error {
	r.checkLocked("block write")
	if err := r.RealmStore.SetAccountBlocked(ctx, code, blocked, reason); err != nil {
		return err
	}
	r.afterWrite = "block"
	return nil
}

func (r *archiveMutationRealm) RecordAccountPnlReset(ctx context.Context, a domain.Account, runID string, entry store.AuditEntry) error {
	r.checkLocked("reset write")
	if err := r.archiveResetRealm.RecordAccountPnlReset(ctx, a, runID, entry); err != nil {
		return err
	}
	r.afterWrite = "reset"
	return nil
}

func (r *archiveMutationRealm) GetAccount(ctx context.Context, code domain.AccountID) (domain.Account, bool, error) {
	if r.afterWrite != "" {
		r.checkLocked(r.afterWrite + " response read")
		r.afterWrite = ""
	}
	return r.RealmStore.GetAccount(ctx, code)
}

func TestArchivedBlockAndPnlResetHoldMutationLockThroughRead(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	n, realm := newTestNode(t, newFakeEngine())
	if _, err := realm.CreateAccount(ctx, domain.Account{Code: "desk", Archived: true, Pnl: "7"}); err != nil {
		t.Fatal(err)
	}
	var checked []string
	n.realm = &archiveMutationRealm{
		archiveResetRealm: archiveResetRealm{realm},
		checkLocked: func(step string) {
			if n.mutate.TryLock() {
				n.mutate.Unlock()
				t.Errorf("%s ran without the mutation lock", step)
			}
			checked = append(checked, step)
		},
	}
	block, err := n.SetAccountBlocked(ctx, NewMutationKey(), "desk", true, "risk", domain.MissingAccountReject, testCaller)
	if err != nil || !block.Blocked || block.Pnl != "7" {
		t.Fatalf("block response: %+v, %v", block, err)
	}
	reset, err := n.ResetAccountPnl(ctx, "desk", "daily", domain.Caller{Source: domain.SourceSystem})
	if err != nil || !reset.Blocked || reset.Pnl != "0" {
		t.Fatalf("reset response: %+v, %v", reset, err)
	}
	want := []string{"block write", "block response read", "reset write", "reset response read"}
	if !slices.Equal(checked, want) {
		t.Errorf("checked %v, want %v", checked, want)
	}
}

func TestClearCurrencyUnknownAccount(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.enforceResolver = true
	n, _ := newTestNode(t, eng)
	if _, err := n.SetAccountCurrency(t.Context(), NewMutationKey(), "unknown", "", testCaller, ""); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("unknown account currency clear: %v, want validation", err)
	}
}

func TestScheduledResetAtRestartReservation(t *testing.T) {
	t.Parallel()
	for _, archived := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			old, next := newFakeEngine(), newFakeEngine()
			defer next.Stop()
			n, r := newTestNode(t, old)
			if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{Code: "desk"}, testCaller, ""); err != nil {
				t.Fatal(err)
			}
			if err := r.SetAccountPnl(ctx, "desk", "7", ""); err != nil {
				t.Fatal(err)
			}
			n.realm = archiveResetRealm{r}
			n.build = fakeBuild(next, &engine.Snapshot{})
			_, release, err := n.beginLane()
			if err != nil {
				t.Fatal(err)
			}
			var row domain.Account
			var resetErr error
			done := make(chan struct{})
			err = n.beginEngineRestartFromLane(func() {
				release()
				go func() {
					defer close(done)
					row, resetErr = n.ResetAccountPnl(ctx, "desk", "daily", domain.Caller{Source: domain.SourceSystem})
				}()
				synctest.Wait()
				select {
				case <-done:
					t.Errorf("reset completed during restart reservation: %v", resetErr)
				default:
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if archived {
				err = r.SetAccountArchived(ctx, "desk", true, nil)
			}
			if err == nil {
				err = n.rebuildEngineFromStore(ctx)
			}
			n.endEngineRestart()
			<-done
			if err != nil || resetErr != nil || row.Pnl != "0" || row.Archived != archived {
				t.Fatalf("boundary after rebuild: %+v %v %v", row, err, resetErr)
			}
			wantCalls := 1
			if archived {
				wantCalls = 0
			}
			if len(old.accountPnlCalls) != 0 || len(next.accountPnlCalls) != wantCalls {
				t.Fatalf("reset engine calls: old=%v new=%v archived=%t", old.accountPnlCalls, next.accountPnlCalls, archived)
			}
		})
	}
}
