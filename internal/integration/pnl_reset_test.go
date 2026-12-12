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
	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	fw "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/store/sqlite"
	"go.openpit.dev/openpit/configure"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"testing"
)

type failingResetRealm struct {
	store.RealmStore
	store.AccountPnlResetStore
}

func (r failingResetRealm) RecordAccountPnlReset(context.Context, domain.Account, string, store.AuditEntry) error {
	return errors.New("reset persistence unavailable")
}

type failingResetStore struct{ store.Store }

func (s failingResetStore) ForRealm(ctx context.Context, id domain.RealmID) (store.RealmStore, error) {
	realm, err := s.Store.ForRealm(ctx, id)
	if err != nil {
		return nil, err
	}
	return failingResetRealm{RealmStore: realm, AccountPnlResetStore: realm.(store.AccountPnlResetStore)}, nil
}
func TestLocalNode_ResetPostEnginePersistenceFailureInvokesFatalShutdown(t *testing.T) {
	ctx := systemCtx()
	db, err := sqlite.New(filepath.Join(t.TempDir(), "failure.db"), domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	fatal := make(chan error, 2)
	n, _, err := node.NewLocalNode(ctx, domain.DefaultRealm, failingResetStore{db}, engine.NewOpenPitEngineBuildFunc(), func(err error) { fatal <- err })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk", Currency: "USD"}, auth.SystemCaller(), domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	seedResetPosition(t, n, "desk")
	realizeResetPosition(t, n, "desk", "88")
	if _, err := n.(node.AccountPnlResetter).ResetAccountPnl(ctx, "desk", "", auth.SystemCaller()); err == nil {
		t.Fatal("post-Engine persistence failure reported success")
	}
	if len(fatal) != 1 {
		t.Fatalf("fatal shutdown calls=%d", len(fatal))
	}
	realm, err := db.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	account, _, err := realm.GetAccount(ctx, "desk")
	if err != nil || account.Pnl != "-12" {
		t.Fatalf("failure invented durable zero %+v %v", account, err)
	}
}

func seedResetPosition(t *testing.T, n node.Node, account domain.AccountID) {
	t.Helper()
	ctx := systemCtx()
	caller := auth.SystemCaller()
	if _, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: "BTC"}, caller); err != nil {
		t.Fatal(err)
	}
	if _, err := n.ApplyAdjustment(ctx, node.NewMutationKey(), account, "", domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "BTC", Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "2"}, AverageEntryPrice: "100"}, domain.MissingAccountReject, caller, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
}

func TestLocalNode_ResetAndFillSerializeWithoutLostPnl(t *testing.T) {
	n, realm := newLocalNode(t)
	ctx := systemCtx()
	caller := auth.SystemCaller()
	if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk", Currency: "USD"}, caller, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	seedResetPosition(t, n, "desk")
	realizeResetPosition(t, n, "desk", "88")
	var group sync.WaitGroup
	group.Add(2)
	start := make(chan struct{})
	failures := make(chan error, 2)
	go func() {
		defer group.Done()
		<-start
		_, err := n.(node.AccountPnlResetter).ResetAccountPnl(ctx, "desk", "", domain.Caller{Source: domain.SourcePanel, Principal: domain.PrincipalOperator})
		failures <- err
	}()
	go func() {
		defer group.Done()
		<-start
		_, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), domain.Order{Account: "desk", BaseAsset: "BTC", QuoteAsset: "USD", Side: domain.OrderSideSell, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "103", DropCopy: true}, domain.MissingAccountReject, caller, nil)
		if err == nil && result.Verdict != domain.VerdictAccept {
			err = errors.New("fill rejected")
		}
		failures <- err
	}()
	close(start)
	group.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	account, _, err := realm.GetAccount(ctx, "desk")
	if err != nil {
		t.Fatal(err)
	}
	audit, err := realm.ListAudit(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range audit {
		if entry.Action == domain.AuditActionResetAccountPnl {
			if entry.Actor != domain.PrincipalOperator || entry.Source != domain.SourcePanel {
				t.Fatalf("manual actor lost: %+v", entry)
			}
			previous := entry.Detail.Params["previousPnl"]
			if (previous == "-12" && account.Pnl == "3") || (previous == "-9" && account.Pnl == "0") {
				return
			}
			t.Fatalf("non-serialized account reset previous=%q final=%q", previous, account.Pnl)
		}
	}
	t.Fatal("reset audit missing")
}

func realizeResetPosition(t *testing.T, n node.Node, account domain.AccountID, price string) {
	t.Helper()
	order, result, err := n.SubmitImmediate(systemCtx(), node.NewMutationKey(), domain.Order{Account: account, BaseAsset: "BTC", QuoteAsset: "USD", Side: domain.OrderSideSell, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: price, DropCopy: true}, domain.MissingAccountReject, auth.SystemCaller(), nil)
	if err != nil || result.Verdict != domain.VerdictAccept || order.Status != domain.OrderStatusFilled {
		t.Fatalf("real Engine fill = %+v %+v %v", order, result, err)
	}
}

func TestLocalNode_ForceAccountPnlResetRetainsHoldingsHistoryAndLatch(t *testing.T) {
	n, realm := newLocalNode(t)
	ctx := systemCtx()
	caller := auth.SystemCaller()
	if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk", Currency: "USD"}, caller, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	seedResetPosition(t, n, "desk")
	realizeResetPosition(t, n, "desk", "88")
	before, _, err := realm.GetAccount(ctx, "desk")
	if err != nil {
		t.Fatal(err)
	}
	if before.Pnl != "-12" {
		t.Fatalf("real Engine realized P&L = %q, want -12", before.Pnl)
	}
	balances, err := n.ListBalances(ctx, "desk", "")
	if err != nil {
		t.Fatal(err)
	}
	history, err := realm.ListAdjustments(ctx, "desk", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.SetAccountBlocked(ctx, node.NewMutationKey(), "desk", true, "retained risk halt", domain.MissingAccountReject, caller); err != nil {
		t.Fatal(err)
	}
	reset := n.(node.AccountPnlResetter)
	got, err := reset.ResetAccountPnl(ctx, "desk", "", caller)
	if err != nil {
		t.Fatal(err)
	}
	if got.Pnl != "0" || got.PnlHaltReason != "" || !got.Blocked {
		t.Fatalf("reset state = %+v", got)
	}
	stored, _, err := realm.GetAccount(ctx, "desk")
	if err != nil || stored.Pnl != "0" || !stored.Blocked {
		t.Fatalf("persisted reset = %+v %v", stored, err)
	}
	afterBalances, err := n.ListBalances(ctx, "desk", "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(balances, afterBalances) {
		t.Fatalf("reset changed holdings: before=%+v after=%+v", balances, afterBalances)
	}
	afterHistory, err := realm.ListAdjustments(ctx, "desk", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(history, afterHistory) {
		t.Fatal("reset changed adjustment history")
	}
	// A subsequent real SDK fill realizes P&L relative to the account's zero,
	// while its position accumulator retains its own cumulative history.
	realizeResetPosition(t, n, "desk", "103")
	got, _, err = realm.GetAccount(ctx, "desk")
	if err != nil || got.Pnl != "3" || !got.Blocked {
		t.Fatalf("continued SDK realization = %+v %v, want 3 with latch", got, err)
	}
	if _, err := reset.ResetAccountPnl(ctx, "missing", "", caller); !errors.Is(err, domain.ErrAccountMissing) {
		t.Fatalf("missing reset = %v", err)
	}
	if _, found, _ := realm.GetAccount(ctx, "missing"); found {
		t.Fatal("missing account was provisioned")
	}
	agent := domain.Caller{Source: domain.SourceMCP, Principal: "agent"}
	if _, err := reset.ResetAccountPnl(ctx, "desk", "", agent); !errors.Is(err, domain.ErrLoosening) {
		t.Fatalf("agent reset = %v", err)
	}
	got, _, _ = realm.GetAccount(ctx, "desk")
	if got.Pnl != "3" {
		t.Fatal("agent reset mutated P&L")
	}
}

func TestArchivedScheduledReset(t *testing.T) {
	for _, state := range []string{"unset", "halted", "realized"} {
		t.Run(state, func(t *testing.T) {
			ctx := systemCtx()
			n, r := newLocalNode(t)
			caller := auth.SystemCaller()
			key := node.NewMutationKey()
			if _, err := n.CreateAccount(ctx, key, domain.Account{Code: "desk", Currency: "USD"}, caller, domain.MissingAssetCreate); err != nil {
				t.Fatal(err)
			}
			if state == "realized" {
				seedResetPosition(t, n, "desk")
				realizeResetPosition(t, n, "desk", "93")
			}
			if state == "halted" {
				scope := backup.Scope{Sections: backup.AllSections}
				archive, err := n.ExportBackup(ctx, key, scope, caller)
				if err != nil {
					t.Fatal(err)
				}
				archive.Data.Accounts[0].PnlHaltReason = domain.PnlHaltReasonMissingFx
				if _, _, err := n.RestoreBackup(ctx, key, archive, backup.RestoreOptions{Mode: backup.RestoreModeReplaceAll, Scope: scope}, caller); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := n.SetAccountArchived(ctx, key, "desk", node.AccountStatusChange{Archived: true}, caller); err != nil {
				t.Fatal(err)
			}
			if _, err := n.SetAccountBlocked(ctx, key, "desk", true, "risk", domain.MissingAccountReject, caller); err != nil {
				t.Fatal(err)
			}
			reset := n.(node.AccountPnlResetter)
			if _, err := reset.ResetAccountPnl(ctx, "desk", "", caller); !errors.Is(err, domain.ErrConflict) {
				t.Fatalf("manual archived reset: %v", err)
			}
			run := "job:2030-01-01T09:00:00.000000000Z"
			for range 2 {
				row, err := reset.ResetAccountPnl(ctx, "desk", run, caller)
				if err != nil || row.Pnl != "0" || row.PnlHaltReason != "" || !row.Archived || !row.Blocked || row.BlockReason != "risk" {
					t.Fatalf("archived reset: %+v %v", row, err)
				}
			}
			if _, _, err := n.SetAccountArchived(ctx, key, "desk", node.AccountStatusChange{Archived: false}, caller); err != nil {
				t.Fatal(err)
			}
			row, _, err := r.GetAccount(ctx, "desk")
			if err != nil || row.Archived || !row.Blocked || row.Pnl != "0" {
				t.Fatalf("reactivated: %+v %v", row, err)
			}
			if state == "realized" {
				if _, err := n.SetAccountBlocked(ctx, key, "desk", false, "", domain.MissingAccountReject, caller); err != nil {
					t.Fatal(err)
				}
				realizeResetPosition(t, n, "desk", "102")
				row, err := reset.ResetAccountPnl(ctx, "desk", run, caller)
				if err != nil || row.Pnl != "2" {
					t.Fatalf("post-reactivation retry: %+v %v", row, err)
				}
			}
			rows, err := r.ListAudit(ctx, 100)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, row := range rows {
				if row.Action == domain.AuditActionResetAccountPnl {
					count++
					if state == "halted" && row.Detail.Code != domain.AuditDetailResetAccountPnlPreviousHalt {
						t.Fatalf("halt audit: %+v", row)
					}
				}
			}
			if count != 1 {
				t.Fatalf("reset audit count=%d", count)
			}
		})
	}
}

func TestLocalNode_ForceResetUnsetAndRestoredHalt(t *testing.T) {
	n, realm := newLocalNode(t)
	ctx := systemCtx()
	caller := auth.SystemCaller()
	if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "unset", Currency: "USD"}, caller, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	reset := n.(node.AccountPnlResetter)
	before, _, err := realm.GetAccount(ctx, "unset")
	if err != nil || before.Pnl != "" {
		t.Fatalf("unset=%+v %v", before, err)
	}
	got, err := reset.ResetAccountPnl(ctx, "unset", "", caller)
	if err != nil || got.Pnl != "0" || got.PnlHaltReason != "" {
		t.Fatalf("force unset=%+v %v", got, err)
	}
	scope := backup.Scope{Sections: backup.AllSections}
	archive, err := n.ExportBackup(ctx, node.NewMutationKey(), scope, caller)
	if err != nil {
		t.Fatal(err)
	}
	archive.Data.Accounts[0].Pnl = ""
	archive.Data.Accounts[0].PnlHaltReason = domain.PnlHaltReasonMissingFx
	if _, _, err := n.RestoreBackup(ctx, node.NewMutationKey(), archive, backup.RestoreOptions{Mode: backup.RestoreModeReplaceAll, Scope: scope}, caller); err != nil {
		t.Fatal(err)
	}
	before, _, err = realm.GetAccount(ctx, "unset")
	if err != nil || before.PnlHaltReason != domain.PnlHaltReasonMissingFx {
		t.Fatalf("restored halt=%+v %v", before, err)
	}
	got, err = reset.ResetAccountPnl(ctx, "unset", "", caller)
	if err != nil || got.Pnl != "0" || got.PnlHaltReason != "" {
		t.Fatalf("force halt=%+v %v", got, err)
	}
}

func TestLocalNode_ResetReceiptSurvivesRenameAndFullRestore(t *testing.T) {
	n, realm := newLocalNode(t)
	ctx := systemCtx()
	caller := auth.SystemCaller()
	if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk", Currency: "USD"}, caller, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	seedResetPosition(t, n, "desk")
	realizeResetPosition(t, n, "desk", "93")
	reset := n.(node.AccountPnlResetter)
	runID := "job:2030-01-01T09:00:00.000000000Z"
	if _, err := reset.ResetAccountPnl(ctx, "desk", runID, caller); err != nil {
		t.Fatal(err)
	}
	realizeResetPosition(t, n, "desk", "102")
	if _, err := n.UpdateAccount(ctx, node.NewMutationKey(), "desk", domain.Account{Code: "renamed"}, caller); err != nil {
		t.Fatal(err)
	}
	got, err := reset.ResetAccountPnl(ctx, "renamed", runID, caller)
	if err != nil || got.Pnl != "2" {
		t.Fatalf("rename retry = %+v %v", got, err)
	}
	archive, err := n.ExportBackup(ctx, node.NewMutationKey(), backup.Scope{Sections: backup.AllSections}, caller)
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.Data.AccountPnlResetReceipts) != 1 || archive.Data.AccountPnlResetReceipts[0].Account != "renamed" {
		t.Fatalf("portable receipts=%+v", archive.Data.AccountPnlResetReceipts)
	}
	target, _ := newLocalNode(t)
	if _, _, err := target.RestoreBackup(ctx, node.NewMutationKey(), archive, backup.RestoreOptions{Mode: backup.RestoreModeReplaceAll, Scope: backup.Scope{Sections: backup.AllSections}}, caller); err != nil {
		t.Fatal(err)
	}
	got, err = target.(node.AccountPnlResetter).ResetAccountPnl(ctx, "renamed", runID, caller)
	if err != nil || got.Pnl != "2" {
		t.Fatalf("restored retry = %+v %v", got, err)
	}
	entries, err := realm.ListAudit(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	resets := 0
	for _, entry := range entries {
		if entry.Action == domain.AuditActionResetAccountPnl {
			resets++
		}
	}
	if resets != 1 {
		t.Fatalf("duplicate retry audit count = %d", resets)
	}
}

type heldResetStore struct {
	store.Store
	mode    string
	held    chan struct{}
	release chan struct{}
}

// heldResetRealm holds the reset of the first account and fails only the write
// that mode names; a mode that names none leaves every write to the store.
type heldResetRealm struct {
	store.RealmStore
	store.AccountPnlResetStore
	mode          string
	held, release chan struct{}
}

var (
	errResetPersistence = errors.New("reset persistence unavailable")
	errResetConversion  = errors.New("invalid reset result")
	errBlockPersistence = errors.New("block persistence unavailable")
)

func (s heldResetStore) ForRealm(ctx context.Context, id domain.RealmID) (store.RealmStore, error) {
	realm, err := s.Store.ForRealm(ctx, id)
	if err != nil {
		return nil, err
	}
	return heldResetRealm{realm, realm.(store.AccountPnlResetStore), s.mode, s.held, s.release}, nil
}
func (r heldResetRealm) AccountPnlResetRecorded(ctx context.Context, id domain.EngineAccountID, run string) (bool, error) {
	account, _, err := r.GetAccount(ctx, "first")
	if err != nil {
		return false, err
	}
	if id == account.EngineAccountID {
		close(r.held)
		<-r.release
	}
	return false, nil
}

type resetResultEngine struct {
	fw.Engine
	mode string
}

func (e resetResultEngine) AppliedSpotFundsAccountPnl(account domain.AccountID, value string, halt domain.PnlHaltReason, result configure.PolicyConfigurationResult) ([]domain.AccountBlock, error) {
	if account == "second" {
		if e.mode == "conversion" {
			return nil, errResetConversion
		}
		if e.mode == "block" {
			return []domain.AccountBlock{{Account: account, Reason: "risk"}}, nil
		}
	}
	return e.Engine.AppliedSpotFundsAccountPnl(account, value, halt, result)
}

func (r heldResetRealm) RecordAccountPnlReset(ctx context.Context, account domain.Account, run string, entry store.AuditEntry) error {
	if r.mode == "persistence" {
		return errResetPersistence
	}
	return r.AccountPnlResetStore.RecordAccountPnlReset(ctx, account, run, entry)
}

func (r heldResetRealm) SetAccountBlock(ctx context.Context, block domain.AccountBlock) error {
	if r.mode == "block" {
		return errBlockPersistence
	}
	return r.RealmStore.SetAccountBlock(ctx, block)
}

func TestResetBatchFatalBeforeFirstLaneCompletes(t *testing.T) {
	for _, tc := range []struct {
		mode  string
		cause error
		// fatals counts the accounts that reach the failing operation: both
		// persist a reset, only the second converts a bad result or is blocked.
		fatals int
	}{
		{"persistence", errResetPersistence, 2},
		{"conversion", errResetConversion, 1},
		{"block", errBlockPersistence, 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx := systemCtx()
			db, err := sqlite.New(filepath.Join(t.TempDir(), "reset.db"), domain.DefaultRealm)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			held, release := make(chan struct{}), make(chan struct{})
			// The buffer takes surplus calls, so they fail the count below.
			fatal := make(chan error, 8)
			n, _, err := node.NewLocalNode(ctx, domain.DefaultRealm, heldResetStore{db, tc.mode, held, release}, func(snap fw.Snapshot) (fw.Engine, error) {
				e, err := engine.NewOpenPitEngineBuildFunc()(snap)
				return resetResultEngine{e, tc.mode}, err
			}, func(err error) { fatal <- err })
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = n.Close() })
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			var accounts []domain.Account
			for _, code := range []domain.AccountID{"first", "second"} {
				a, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: code}, auth.SystemCaller(), domain.MissingAssetCreate)
				if err != nil {
					t.Fatal(err)
				}
				accounts = append(accounts, a)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = n.(node.PnlResetHost).ResetAccountsPnl(ctx, accounts, "daily", auth.SystemCaller())
			}()
			<-held
			causes := []error{<-fatal}
			select {
			case <-done:
				t.Fatal("batch completed while first lane held")
			default:
			}
			unblock()
			<-done
			for len(fatal) > 0 {
				causes = append(causes, <-fatal)
			}
			if len(causes) != tc.fatals {
				t.Fatalf("fatal calls = %v, want %d", causes, tc.fatals)
			}
			for _, cause := range causes {
				if !errors.Is(cause, tc.cause) {
					t.Fatalf("fatal call = %v, want cause %v", cause, tc.cause)
				}
			}
		})
	}
}

func TestResetBatchBeyondDefaultDispatcherCap(t *testing.T) {
	ctx := systemCtx()
	db, err := sqlite.New(filepath.Join(t.TempDir(), "many.db"), domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	realm, err := db.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	count := 32*runtime.NumCPU() + 1
	accounts := make([]domain.Account, 0, count)
	for i := 0; i < count; i++ {
		a, err := realm.CreateAccount(ctx, domain.Account{Code: domain.AccountID(fmt.Sprintf("account-%d", i)), Pnl: "1"})
		if err != nil {
			t.Fatal(err)
		}
		accounts = append(accounts, a)
	}
	n, _, err := node.NewLocalNode(ctx, domain.DefaultRealm, db, engine.NewOpenPitEngineBuildFunc(), unexpectedFatalShutdown(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	result, err := n.(node.PnlResetHost).ResetAccountsPnl(ctx, accounts, "daily", auth.SystemCaller())
	if err != nil || result.Applied != count || result.Failed != 0 {
		t.Fatalf("reset = %+v, %v", result, err)
	}
}

// The owner's case: a round trip on an account without a currency leaves every
// balance at zero and the account's P&L stopped. The currency edit starts the
// calculation over, in the engine as well as in the store.
func TestLocalNode_FirstCurrencyAfterRoundTripRestartsPnl(t *testing.T) {
	n, realm := newLocalNode(t)
	ctx := systemCtx()
	caller := auth.SystemCaller()
	if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk"}, caller, ""); err != nil {
		t.Fatal(err)
	}
	for _, asset := range []string{"BTC", "USD"} {
		if _, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: asset}, caller); err != nil {
			t.Fatal(err)
		}
	}
	trade := func(side domain.OrderSide, quantity, price string) {
		t.Helper()
		order, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), domain.Order{
			Account: "desk", BaseAsset: "BTC", QuoteAsset: "USD", Side: side,
			AmountKind: domain.OrderAmountKindQuantity, AmountValue: quantity, Price: price, DropCopy: true,
		}, domain.MissingAccountReject, caller, nil)
		if err != nil || result.Verdict != domain.VerdictAccept || order.Status != domain.OrderStatusFilled {
			t.Fatalf("%s %s at %s = %+v %+v %v", side, quantity, price, order, result, err)
		}
	}
	trade(domain.OrderSideBuy, "2", "10")
	trade(domain.OrderSideSell, "2", "10")
	account, _, err := realm.GetAccount(ctx, "desk")
	if err != nil || account.PnlHaltReason != domain.PnlHaltReasonMissingAccountCurrency {
		t.Fatalf("round trip left %+v %v, want the missing-currency halt", account, err)
	}

	if _, err := n.SetAccountCurrency(ctx, node.NewMutationKey(), "desk", "USD", caller, domain.MissingAssetReject); err != nil {
		t.Fatalf("SetAccountCurrency: %v", err)
	}
	account, _, err = realm.GetAccount(ctx, "desk")
	if err != nil || account.Currency != "USD" || account.Pnl != "0" || account.PnlHaltReason != "" {
		t.Fatalf("edited account = %+v %v, want USD and a zero P&L", account, err)
	}

	trade(domain.OrderSideBuy, "2", "10")
	trade(domain.OrderSideSell, "2", "13")
	account, _, err = realm.GetAccount(ctx, "desk")
	if err != nil || account.Pnl != "6" || account.PnlHaltReason != "" {
		t.Fatalf("account after new trades = %+v %v, want P&L 6", account, err)
	}
}
