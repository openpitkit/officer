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
	"maps"
	"reflect"
	"testing"

	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/store"
)

type cancelMutationRealm struct {
	store.RealmStore
	operation   string
	readsLeft   int
	cancel      context.CancelFunc
	committed   bool
	auditCaller domain.Caller
	policy      domain.TestExecutionPolicyState
}

func (r *cancelMutationRealm) afterCommit(operation string, err error) {
	if err == nil && r.operation == operation {
		r.committed = true
		r.cancel()
	}
}

func (r *cancelMutationRealm) afterRead(operation string) {
	if r.operation == operation {
		r.readsLeft--
		if r.readsLeft <= 0 {
			r.cancel()
		}
	}
}

func (r *cancelMutationRealm) GetAccount(ctx context.Context, code domain.AccountID) (domain.Account, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.Account{}, false, err
	}
	value, found, err := r.RealmStore.GetAccount(ctx, code)
	if err == nil {
		r.afterRead("GetAccount")
	}
	return value, found, err
}

func (r *cancelMutationRealm) GetGroup(ctx context.Context, code string) (domain.AccountGroup, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.AccountGroup{}, false, err
	}
	value, found, err := r.RealmStore.GetGroup(ctx, code)
	if err == nil {
		r.afterRead("GetGroup")
	}
	return value, found, err
}

func (r *cancelMutationRealm) GetAsset(ctx context.Context, code string) (domain.Asset, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.Asset{}, false, err
	}
	value, found, err := r.RealmStore.GetAsset(ctx, code)
	if err == nil {
		r.afterRead("GetAsset")
	}
	return value, found, err
}

func (r *cancelMutationRealm) CreateAsset(ctx context.Context, asset domain.Asset) (domain.Asset, error) {
	if err := ctx.Err(); err != nil {
		return domain.Asset{}, err
	}
	value, err := r.RealmStore.CreateAsset(ctx, asset)
	r.afterCommit("CreateAsset", err)
	if err == nil {
		err = ctx.Err()
	}
	return value, err
}

func (r *cancelMutationRealm) SetAccountBlocked(ctx context.Context, code domain.AccountID, blocked bool, reason string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.SetAccountBlocked(ctx, code, blocked, reason)
	r.afterCommit("SetAccountBlocked", err)
	if err == nil {
		err = ctx.Err()
	}
	return err
}

func (r *cancelMutationRealm) CreateAccount(ctx context.Context, account domain.Account) (domain.Account, error) {
	created, err := r.RealmStore.CreateAccount(ctx, account)
	r.afterCommit("CreateAccount", err)
	return created, err
}

func (r *cancelMutationRealm) CreateGroup(ctx context.Context, group domain.AccountGroup) (domain.AccountGroup, error) {
	if err := ctx.Err(); err != nil {
		return domain.AccountGroup{}, err
	}
	value, err := r.RealmStore.CreateGroup(ctx, group)
	r.afterCommit("CreateGroup", err)
	if err == nil {
		err = ctx.Err()
	}
	return value, err
}

func (r *cancelMutationRealm) UpdateGroup(ctx context.Context, oldCode string, group domain.AccountGroup) (domain.AccountGroup, error) {
	if err := ctx.Err(); err != nil {
		return domain.AccountGroup{}, err
	}
	value, err := r.RealmStore.UpdateGroup(ctx, oldCode, group)
	r.afterCommit("UpdateGroup", err)
	if err == nil {
		err = ctx.Err()
	}
	return value, err
}

func (r *cancelMutationRealm) UpdateAccount(ctx context.Context, oldCode domain.AccountID, account domain.Account) (domain.Account, error) {
	if err := ctx.Err(); err != nil {
		return domain.Account{}, err
	}
	value, err := r.RealmStore.UpdateAccount(ctx, oldCode, account)
	r.afterCommit("UpdateAccount", err)
	if err == nil {
		err = ctx.Err()
	}
	return value, err
}

func (r *cancelMutationRealm) SetGroupNotes(ctx context.Context, code, notes string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.SetGroupNotes(ctx, code, notes)
	r.afterCommit("SetGroupNotes", err)
	if err == nil {
		err = ctx.Err()
	}
	return err
}

func (r *cancelMutationRealm) PutPositionLimit(ctx context.Context, limit domain.LimitPosition) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.PutPositionLimit(ctx, limit)
	r.afterCommit("PutPositionLimit", err)
	return err
}

func (r *cancelMutationRealm) ListPositionLimits(ctx context.Context, account domain.AccountID) ([]domain.LimitPosition, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return r.RealmStore.ListPositionLimits(ctx, account)
}

func (r *cancelMutationRealm) PutSpotFundsPnlBoundsLimit(ctx context.Context, limit domain.LimitSpotFundsPnlBounds) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.PutSpotFundsPnlBoundsLimit(ctx, limit)
	r.afterCommit("PutSpotFundsPnlBoundsLimit", err)
	return err
}

func (r *cancelMutationRealm) ListSpotFundsPnlBoundsLimits(ctx context.Context, account domain.AccountID) ([]domain.LimitSpotFundsPnlBounds, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return r.RealmStore.ListSpotFundsPnlBoundsLimits(ctx, account)
}

func (r *cancelMutationRealm) AppendAudit(ctx context.Context, entry store.AuditEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.operation != "" {
		caller, err := auth.CallerFromContext(ctx)
		if err != nil {
			return err
		}
		r.auditCaller = caller
	}
	return r.RealmStore.AppendAudit(ctx, entry)
}

func (r *cancelMutationRealm) AppendAuditBatch(ctx context.Context, entries []store.AuditEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	r.auditCaller = caller
	return r.RealmStore.AppendAuditBatch(ctx, entries)
}

func (r *cancelMutationRealm) CreateMarketDataInstance(ctx context.Context, instance domain.MarketDataInstance) (domain.MarketDataInstance, error) {
	if err := ctx.Err(); err != nil {
		return domain.MarketDataInstance{}, err
	}
	value, err := r.RealmStore.CreateMarketDataInstance(ctx, instance)
	r.afterCommit("CreateMarketDataInstance", err)
	return value, err
}

func (r *cancelMutationRealm) SetMarketDataInstanceEnabled(ctx context.Context, id domain.ExternalID, enabled bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.SetMarketDataInstanceEnabled(ctx, id, enabled)
	r.afterCommit("SetMarketDataInstanceEnabled", err)
	return err
}

func (r *cancelMutationRealm) UpdateMarketDataInstanceSettings(ctx context.Context, id domain.ExternalID, label, credentials string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.UpdateMarketDataInstanceSettings(ctx, id, label, credentials)
	r.afterCommit("UpdateMarketDataInstanceSettings", err)
	return err
}

func (r *cancelMutationRealm) DeleteMarketDataInstance(ctx context.Context, id domain.ExternalID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.DeleteMarketDataInstance(ctx, id)
	r.afterCommit("DeleteMarketDataInstance", err)
	return err
}

func (r *cancelMutationRealm) UpsertMarketDataInstrument(ctx context.Context, instrument domain.MarketDataInstrument) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.UpsertMarketDataInstrument(ctx, instrument)
	r.afterCommit("UpsertMarketDataInstrument", err)
	return err
}

func (r *cancelMutationRealm) SetMarketDataInstrumentEnabled(ctx context.Context, instance domain.ExternalID, symbol string, enabled bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.SetMarketDataInstrumentEnabled(ctx, instance, symbol, enabled)
	r.afterCommit("SetMarketDataInstrumentEnabled", err)
	return err
}

func (r *cancelMutationRealm) DeleteMarketDataInstrument(ctx context.Context, instance domain.ExternalID, symbol string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.DeleteMarketDataInstrument(ctx, instance, symbol)
	r.afterCommit("DeleteMarketDataInstrument", err)
	return err
}

func (r *cancelMutationRealm) CreateTradingConnection(ctx context.Context, connection domain.TradingConnection) (domain.TradingConnection, error) {
	if err := ctx.Err(); err != nil {
		return domain.TradingConnection{}, err
	}
	value, err := r.RealmStore.CreateTradingConnection(ctx, connection)
	r.afterCommit("CreateTradingConnection", err)
	return value, err
}

func (r *cancelMutationRealm) UpdateTradingConnectionSettings(ctx context.Context, id domain.ExternalID, label, credentials string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.UpdateTradingConnectionSettings(ctx, id, label, credentials)
	r.afterCommit("UpdateTradingConnectionSettings", err)
	return err
}

func (r *cancelMutationRealm) SetTradingConnectionEnabled(ctx context.Context, id domain.ExternalID, enabled bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.SetTradingConnectionEnabled(ctx, id, enabled)
	r.afterCommit("SetTradingConnectionEnabled", err)
	return err
}

func (r *cancelMutationRealm) DeleteTradingConnection(ctx context.Context, id domain.ExternalID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.DeleteTradingConnection(ctx, id)
	r.afterCommit("DeleteTradingConnection", err)
	return err
}

func (r *cancelMutationRealm) UpsertTradingInstrument(ctx context.Context, instrument domain.TradingInstrument) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.UpsertTradingInstrument(ctx, instrument)
	r.afterCommit("UpsertTradingInstrument", err)
	return err
}

func (r *cancelMutationRealm) DeleteTradingInstrument(ctx context.Context, connection domain.ExternalID, symbol string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.DeleteTradingInstrument(ctx, connection, symbol)
	r.afterCommit("DeleteTradingInstrument", err)
	return err
}

func (r *cancelMutationRealm) SetTradingConnectionFeeAccount(ctx context.Context, connection domain.ExternalID, account domain.AccountID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.SetTradingConnectionFeeAccount(ctx, connection, account)
	r.afterCommit("SetTradingConnectionFeeAccount", err)
	return err
}

func (r *cancelMutationRealm) RemoveTradingAccess(ctx context.Context, connection domain.ExternalID, account domain.AccountID, group string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.RemoveTradingAccess(ctx, connection, account, group)
	r.afterCommit("RemoveTradingAccess", err)
	return err
}

func (r *cancelMutationRealm) UpdateAsset(ctx context.Context, oldCode string, asset domain.Asset) (domain.Asset, error) {
	if err := ctx.Err(); err != nil {
		return domain.Asset{}, err
	}
	value, err := r.RealmStore.UpdateAsset(ctx, oldCode, asset)
	r.afterCommit("UpdateAsset", err)
	if err == nil {
		err = ctx.Err()
	}
	return value, err
}

func (r *cancelMutationRealm) CreateAssetClass(ctx context.Context, class domain.AssetClass) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.CreateAssetClass(ctx, class)
	r.afterCommit("CreateAssetClass", err)
	return err
}

func (r *cancelMutationRealm) UpdateAssetClass(ctx context.Context, oldCode string, class domain.AssetClass) (domain.AssetClass, error) {
	if err := ctx.Err(); err != nil {
		return domain.AssetClass{}, err
	}
	value, err := r.RealmStore.UpdateAssetClass(ctx, oldCode, class)
	r.afterCommit("UpdateAssetClass", err)
	return value, err
}

func (r *cancelMutationRealm) DeleteAssetClass(ctx context.Context, code string, force bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.DeleteAssetClass(ctx, code, force)
	r.afterCommit("DeleteAssetClass", err)
	return err
}

func (r *cancelMutationRealm) SetAccountNotes(ctx context.Context, account domain.AccountID, notes string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.SetAccountNotes(ctx, account, notes)
	r.afterCommit("SetAccountNotes", err)
	if err == nil {
		err = ctx.Err()
	}
	return err
}

func (r *cancelMutationRealm) SetMcpAccess(ctx context.Context, command string, enabled bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.SetMcpAccess(ctx, command, enabled)
	r.afterCommit("SetMcpAccess", err)
	return err
}

func (r *cancelMutationRealm) SetSetting(ctx context.Context, key, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := r.RealmStore.SetSetting(ctx, key, value)
	r.afterCommit("SetSetting", err)
	return err
}

// The memory store has no execution-policy persistence; this realm keeps the
// committed snapshot so the same cancellation boundary covers its audit.
func (r *cancelMutationRealm) ReplaceTestExecutionPolicy(ctx context.Context, _ domain.ExternalID, policy domain.TestExecutionPolicy) (domain.TestExecutionPolicyState, domain.TestExecutionPolicyState, error) {
	if err := ctx.Err(); err != nil {
		return domain.TestExecutionPolicyState{}, domain.TestExecutionPolicyState{}, err
	}
	previous := r.policy
	r.policy.Revision++
	r.policy.Policy = policy
	r.afterCommit("ReplaceTestExecutionPolicy", nil)
	return previous, r.policy, nil
}

func TestLocalNode_MutationAuditSurvivesRequestCancellation(t *testing.T) {
	for _, tc := range []struct {
		operation string
		action    domain.AuditAction
	}{
		{"CreateMarketDataInstance", domain.AuditActionSetMarketData},
		{"SetMarketDataInstanceEnabled", domain.AuditActionSetMarketData},
		{"UpdateMarketDataInstanceSettings", domain.AuditActionSetMarketData},
		{"DeleteMarketDataInstance", domain.AuditActionSetMarketData},
		{"UpsertMarketDataInstrument", domain.AuditActionSetMarketData},
		{"SetMarketDataInstrumentEnabled", domain.AuditActionSetMarketData},
		{"DeleteMarketDataInstrument", domain.AuditActionSetMarketData},
		{"CreateTradingConnection", domain.AuditActionSetTrading},
		{"UpdateTradingConnectionSettings", domain.AuditActionSetTrading},
		{"SetTradingConnectionEnabled", domain.AuditActionSetTrading},
		{"DeleteTradingConnection", domain.AuditActionSetTrading},
		{"UpsertTradingInstrument", domain.AuditActionSetTrading},
		{"DeleteTradingInstrument", domain.AuditActionSetTrading},
		{"SetTradingConnectionFeeAccount", domain.AuditActionSetTrading},
		{"RemoveTradingAccess", domain.AuditActionSetTrading},
		{"UpdateAsset", domain.AuditActionUpdateAsset},
		{"CreateAsset", domain.AuditActionCreateAsset},
		{"SetAccountBlocked", domain.AuditActionBlock},
		{"SetGroupNotes", domain.AuditActionSetGroupNotes},
		{"CreateAssetClass", domain.AuditActionCreateAssetClass},
		{"UpdateAssetClass", domain.AuditActionUpdateAssetClass},
		{"DeleteAssetClass", domain.AuditActionDeleteAssetClass},
		{"SetAccountNotes", domain.AuditActionSetNotes},
		{"SetMcpAccess", domain.AuditActionSetMcpAccess},
		{"SetSetting", domain.AuditActionSetSetting},
		{"ReplaceTestExecutionPolicy", domain.AuditActionSetTrading},
	} {
		operation := tc.operation
		t.Run(operation, func(t *testing.T) {
			ctx, cancel := context.WithCancel(auth.ContextWithCaller(context.Background(), testCaller))
			defer cancel()
			var realm *cancelMutationRealm
			st := newRealmWrapStore(newMemoryStore("audit-cancellation.db"), func(inner store.RealmStore) store.RealmStore {
				realm = &cancelMutationRealm{RealmStore: inner}
				return realm
			})
			if err := st.Migrate(context.Background()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			n := newTestNodeWithStore(t, st, newFakeEngine(), failOnFatal(t))
			bindMemoryTradingProviders(t, realm.RealmStore.(*memoryRealm).store, map[string]bool{domain.TradingProviderAlpaca: false})
			background := context.Background()
			if _, err := n.CreateAccount(background, NewMutationKey(), domain.Account{Code: "account"}, testCaller, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			if operation == "SetAccountBlocked" {
				n.build = fakeBuild(newFakeEngine(), &engine.Snapshot{})
				if _, _, err := n.SetAccountArchived(background, NewMutationKey(), "account", AccountStatusChange{Archived: true}, testCaller); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := n.CreateGroup(background, NewMutationKey(), domain.AccountGroup{Code: "desk"}, testCaller, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			instance, err := realm.CreateMarketDataInstance(background, domain.MarketDataInstance{Provider: domain.MarketDataProviderBYO, Label: "quotes", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			instrument := domain.MarketDataInstrument{Instance: instance.ExternalID, ExternalSymbol: "AAPL/USD", BaseAsset: "AAPL", QuoteAsset: "USD", Enabled: true, ManualPrice: "100"}
			if err := realm.UpsertMarketDataInstrument(background, instrument); err != nil {
				t.Fatal(err)
			}
			connection := domain.TradingConnection{Provider: domain.TradingProviderAlpaca, Label: "paper", Mode: domain.TradingModePaper, VenueIdentity: "venue", Credentials: "{}"}
			if operation != "CreateTradingConnection" {
				connection, err = realm.CreateTradingConnection(background, connection)
				if err != nil {
					t.Fatal(err)
				}
			}
			mapping := domain.TradingInstrument{Connection: connection.ExternalID, ExternalSymbol: "AAPL", BaseAsset: "AAPL", QuoteAsset: "USD", Enabled: true}
			if operation == "DeleteTradingInstrument" {
				if err := realm.UpsertTradingInstrument(background, mapping); err != nil {
					t.Fatal(err)
				}
			}
			if operation == "RemoveTradingAccess" {
				if err := realm.PutTradingAccess(background, domain.TradingAccess{Account: "account", Connection: connection.ExternalID}); err != nil {
					t.Fatal(err)
				}
			}
			class := domain.AssetClass{Code: "equity", Title: "Equity"}
			if operation != "CreateAssetClass" {
				if err := realm.CreateAssetClass(background, class); err != nil {
					t.Fatal(err)
				}
			}
			before, err := n.ListAudit(background, 100)
			if err != nil {
				t.Fatal(err)
			}
			realm.operation, realm.cancel = operation, cancel
			var mutationErr error
			switch operation {
			case "CreateMarketDataInstance":
				_, mutationErr = n.CreateMarketDataInstance(ctx, NewMutationKey(), domain.MarketDataInstance{Provider: domain.MarketDataProviderBYO, Label: "new quotes"}, testCaller)
			case "SetMarketDataInstanceEnabled":
				mutationErr = n.SetMarketDataInstanceEnabled(ctx, NewMutationKey(), instance.ExternalID, false, testCaller)
			case "UpdateMarketDataInstanceSettings":
				mutationErr = n.UpdateMarketDataInstanceSettings(ctx, NewMutationKey(), instance.ExternalID, "renamed", "{}", testCaller)
			case "DeleteMarketDataInstance":
				mutationErr = n.DeleteMarketDataInstance(ctx, NewMutationKey(), instance.ExternalID, testCaller)
			case "UpsertMarketDataInstrument":
				instrument.ManualPrice = "101"
				mutationErr = n.UpsertMarketDataInstrument(ctx, NewMutationKey(), instrument, testCaller, domain.MissingAssetReject)
			case "SetMarketDataInstrumentEnabled":
				mutationErr = n.SetMarketDataInstrumentEnabled(ctx, NewMutationKey(), instance.ExternalID, instrument.ExternalSymbol, false, testCaller)
			case "DeleteMarketDataInstrument":
				mutationErr = n.DeleteMarketDataInstrument(ctx, NewMutationKey(), instance.ExternalID, instrument.ExternalSymbol, testCaller)
			case "CreateTradingConnection":
				_, mutationErr = n.CreateTradingConnection(ctx, NewMutationKey(), connection, testCaller)
			case "UpdateTradingConnectionSettings":
				mutationErr = n.UpdateTradingConnectionSettings(ctx, NewMutationKey(), connection.ExternalID, "renamed", "{}", testCaller)
			case "SetTradingConnectionEnabled":
				mutationErr = n.SetTradingConnectionEnabled(ctx, NewMutationKey(), connection.ExternalID, true, testCaller)
			case "DeleteTradingConnection":
				mutationErr = n.DeleteTradingConnection(ctx, NewMutationKey(), connection.ExternalID, testCaller)
			case "UpsertTradingInstrument":
				mutationErr = n.UpsertTradingInstrument(ctx, NewMutationKey(), mapping, testCaller, domain.MissingAssetReject)
			case "DeleteTradingInstrument":
				mutationErr = n.DeleteTradingInstrument(ctx, NewMutationKey(), connection.ExternalID, mapping.ExternalSymbol, testCaller)
			case "SetTradingConnectionFeeAccount":
				mutationErr = n.SetTradingConnectionFeeAccount(ctx, NewMutationKey(), connection.ExternalID, "account", testCaller)
			case "RemoveTradingAccess":
				mutationErr = n.RemoveTradingAccess(ctx, NewMutationKey(), connection.ExternalID, "account", "", false, testCaller)
			case "UpdateAsset":
				_, mutationErr = n.UpdateAsset(ctx, NewMutationKey(), "AAPL", domain.Asset{Code: "AAPL", Title: "Apple"}, testCaller)
			case "CreateAsset":
				_, mutationErr = n.CreateAsset(ctx, NewMutationKey(), domain.Asset{Code: "GOLD"}, testCaller)
			case "SetAccountBlocked":
				_, mutationErr = n.SetAccountBlocked(ctx, NewMutationKey(), "account", true, "reason", domain.MissingAccountReject, testCaller)
			case "SetGroupNotes":
				_, mutationErr = n.SetGroupNotes(ctx, NewMutationKey(), "desk", "changed", testCaller)
			case "CreateAssetClass":
				_, mutationErr = n.CreateAssetClass(ctx, NewMutationKey(), class, testCaller)
			case "UpdateAssetClass":
				class.Title = "Equities"
				_, mutationErr = n.UpdateAssetClass(ctx, NewMutationKey(), class.Code, class, testCaller)
			case "DeleteAssetClass":
				mutationErr = n.DeleteAssetClass(ctx, NewMutationKey(), class.Code, false, testCaller)
			case "SetAccountNotes":
				_, mutationErr = n.SetAccountNotes(ctx, NewMutationKey(), "account", "changed", testCaller)
			case "SetMcpAccess":
				mutationErr = n.SetMcpAccess(ctx, NewMutationKey(), "get_account_state", true, testCaller)
			case "SetSetting":
				mutationErr = n.SetSetting(ctx, NewMutationKey(), "audit_test", "changed", testCaller)
			case "ReplaceTestExecutionPolicy":
				_, mutationErr = n.ReplaceTestExecutionPolicy(ctx, NewMutationKey(), connection.ExternalID, domain.TestExecutionPolicy{Rules: []domain.TestExecutionRule{}}, testCaller)
			}
			if !realm.committed || !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatal("mutation did not cancel its request after commit")
			}
			if mutationErr != nil {
				t.Errorf("committed mutation: %v", mutationErr)
			}
			switch operation {
			case "UpdateAsset", "CreateAsset":
				code, title := "AAPL", "Apple"
				if operation == "CreateAsset" {
					code, title = "GOLD", ""
				}
				asset, found, err := realm.RealmStore.GetAsset(background, code)
				eng := n.currentEngine().(*fakeEngine)
				if err != nil || !found || asset.Title != title || eng.assetResolverIDs[code] != asset.EngineAssetID {
					t.Fatalf("stored asset=%+v found=%v err=%v resolver=%v", asset, found, err, eng.assetResolverIDs)
				}
			case "SetAccountNotes", "SetAccountBlocked":
				account, found, err := realm.RealmStore.GetAccount(background, "account")
				if err != nil || !found || (operation == "SetAccountNotes" && account.Notes != "changed") || (operation == "SetAccountBlocked" && (!account.Archived || !account.Blocked || account.BlockReason != "reason")) {
					t.Fatalf("stored account=%+v found=%v err=%v", account, found, err)
				}
				if operation == "SetAccountBlocked" {
					if _, exists := n.currentEngine().(*fakeEngine).accountResolverIDs["account"]; exists {
						t.Fatal("archived account entered the engine")
					}
				}
			case "SetGroupNotes":
				group, found, err := realm.RealmStore.GetGroup(background, "desk")
				if err != nil || !found || group.Notes != "changed" {
					t.Fatalf("stored group=%+v found=%v err=%v", group, found, err)
				}
			}
			rows, err := n.ListAudit(background, 100)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != len(before)+1 {
				t.Fatalf("audit rows = %d, want %d after %s", len(rows), len(before)+1, operation)
			}
			if rows[0].Action != tc.action {
				t.Fatalf("audit action = %s, want %s", rows[0].Action, tc.action)
			}
			if (operation == "UpdateAsset" && rows[0].Asset != "AAPL") ||
				(operation == "CreateAsset" && rows[0].Asset != "GOLD") ||
				((operation == "SetAccountBlocked" || operation == "SetAccountNotes") && rows[0].Account != "account") ||
				(operation == "SetGroupNotes" && rows[0].Group != "desk") {
				t.Fatalf("audit identity = %+v", rows[0])
			}
			if realm.auditCaller != testCaller {
				t.Fatalf("context caller = %+v, want %+v", realm.auditCaller, testCaller)
			}
			if rows[0].Actor != testCaller.Principal || rows[0].Source != testCaller.Source {
				t.Fatalf("audit attribution = %+v", rows[0])
			}
		})
	}
}

func TestLocalNode_CancelledMutationWritesNothing(t *testing.T) {
	n, inner := newTestNode(t, newFakeEngine())
	realm := &cancelMutationRealm{RealmStore: inner}
	n.realm = realm
	before, err := n.ListAudit(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = n.SetSetting(ctx, NewMutationKey(), "audit_test", "changed", testCaller)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled mutation = %v", err)
	}
	if _, found, err := inner.GetSetting(context.Background(), "audit_test"); err != nil || found {
		t.Fatalf("cancelled mutation stored setting: found %v, err %v", found, err)
	}
	rows, err := n.ListAudit(context.Background(), 100)
	if err != nil || len(rows) != len(before) {
		t.Fatalf("cancelled mutation wrote audit: rows %d, err %v", len(rows), err)
	}
	for _, tc := range []struct {
		name      string
		lastRead  string
		readsLeft int
	}{
		{"UpdateAccount", "GetAccount", 1},
		{"UpdateGroup", "GetGroup", 1},
		{"CreateGroup", "", 0},
		{"CreateGroupCurrency", "GetAsset", 1},
		{"EnsureGroup", "GetGroup", 1},
		{"CreateAsset", "", 0},
		{"PublishMissingAsset", "CreateAssetClass", 0},
		{"UpdateAsset", "", 0},
		{"ArchivedAccountBlock", "GetAccount", 3},
		{"SetAccountNotes", "GetAccount", 1},
		{"SetGroupNotes", "GetGroup", 1},
	} {
		for _, afterRead := range []bool{false, true} {
			if afterRead && tc.lastRead == "" {
				continue
			}
			phase := "before"
			if afterRead {
				phase = "after last read"
			}
			t.Run(tc.name+"/"+phase, func(t *testing.T) {
				background := context.Background()
				n, inner := newTestNode(t, newFakeEngine())
				if _, err := n.CreateAccount(background, NewMutationKey(), domain.Account{Code: "existing"}, testCaller, domain.MissingAssetReject); err != nil {
					t.Fatal(err)
				}
				if _, err := n.CreateGroup(background, NewMutationKey(), domain.AccountGroup{Code: "existing"}, testCaller, domain.MissingAssetReject); err != nil {
					t.Fatal(err)
				}
				if tc.name == "ArchivedAccountBlock" {
					n.build = fakeBuild(newFakeEngine(), &engine.Snapshot{})
					if _, _, err := n.SetAccountArchived(background, NewMutationKey(), "existing", AccountStatusChange{Archived: true}, testCaller); err != nil {
						t.Fatal(err)
					}
				}
				eng := n.currentEngine().(*fakeEngine)
				snapshot := func() []any {
					accounts, accountErr := inner.ListAccounts(background)
					groups, groupErr := inner.ListGroups(background)
					assets, assetErr := inner.ListAssets(background)
					audit, auditErr := n.ListAudit(background, 100)
					if err := errors.Join(accountErr, groupErr, assetErr, auditErr); err != nil {
						t.Fatal(err)
					}
					return []any{accounts, groups, assets, audit,
						maps.Clone(eng.accountResolverIDs), maps.Clone(eng.groupResolverIDs), maps.Clone(eng.assetResolverIDs),
						maps.Clone(eng.knownAccounts), maps.Clone(eng.knownGroups), maps.Clone(eng.knownAssets)}
				}
				before := snapshot()
				ctx, cancel := context.WithCancel(background)
				defer cancel()
				realm := &cancelMutationRealm{RealmStore: inner, cancel: cancel, readsLeft: tc.readsLeft}
				n.realm = realm
				if afterRead {
					realm.operation = tc.lastRead
				} else {
					cancel()
				}
				var err error
				switch tc.name {
				case "UpdateAccount":
					_, err = n.UpdateAccount(ctx, NewMutationKey(), "existing", domain.Account{Code: "renamed"}, testCaller)
				case "UpdateGroup":
					_, err = n.UpdateGroup(ctx, NewMutationKey(), "existing", domain.AccountGroup{Code: "renamed"}, testCaller)
				case "CreateGroup", "CreateGroupCurrency":
					group := domain.AccountGroup{Code: "new"}
					if tc.name == "CreateGroupCurrency" {
						group.Currency = "USD"
					}
					_, err = n.CreateGroup(ctx, NewMutationKey(), group, testCaller, domain.MissingAssetReject)
				case "EnsureGroup":
					_, err = n.SetGroupNotes(ctx, NewMutationKey(), "new", "note", testCaller)
				case "CreateAsset":
					_, err = n.CreateAsset(ctx, NewMutationKey(), domain.Asset{Code: "GOLD"}, testCaller)
				case "PublishMissingAsset":
					_, err = n.SetAccountCurrency(ctx, NewMutationKey(), "existing", "GOLD", testCaller, domain.MissingAssetCreate)
				case "UpdateAsset":
					_, err = n.UpdateAsset(ctx, NewMutationKey(), "AAPL", domain.Asset{Code: "AAPL", Title: "changed"}, testCaller)
				case "ArchivedAccountBlock":
					_, err = n.SetAccountBlocked(ctx, NewMutationKey(), "existing", true, "reason", domain.MissingAccountReject, testCaller)
				case "SetAccountNotes":
					_, err = n.SetAccountNotes(ctx, NewMutationKey(), "existing", "changed", testCaller)
				case "SetGroupNotes":
					_, err = n.SetGroupNotes(ctx, NewMutationKey(), "existing", "changed", testCaller)
				}
				if !errors.Is(err, context.Canceled) || ctx.Err() == nil {
					t.Errorf("cancelled mutation = %v, request = %v", err, ctx.Err())
				}
				if after := snapshot(); !reflect.DeepEqual(before, after) {
					t.Errorf("cancelled mutation changed store, engine or audit: before=%+v after=%+v", before, after)
				}
				if afterRead && tc.name == "PublishMissingAsset" {
					if _, found, err := inner.GetAssetClass(background, autoCreatedAssetClassCode); err != nil || !found {
						t.Fatalf("asset class found=%v err=%v", found, err)
					}
				}
			})
		}
	}
}

func TestLocalNode_CreateAccountRuntimeSurvivesRequestCancellation(t *testing.T) {
	for _, withCurrency := range []bool{false, true} {
		name := "group and block"
		if withCurrency {
			name = "currency group and block"
		}
		t.Run(name, func(t *testing.T) {
			eng := newFakeEngine()
			var realm *cancelMutationRealm
			st := newRealmWrapStore(newMemoryStore("create-account-cancellation.db"), func(inner store.RealmStore) store.RealmStore {
				realm = &cancelMutationRealm{RealmStore: inner}
				return realm
			})
			if err := st.Migrate(context.Background()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			n := newTestNodeWithStore(t, st, eng, failOnFatal(t))
			if _, err := n.CreateGroup(context.Background(), NewMutationKey(), domain.AccountGroup{Code: "desk"}, testCaller, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(auth.ContextWithCaller(context.Background(), testCaller))
			defer cancel()
			realm.operation, realm.cancel = "CreateAccount", cancel
			account := domain.Account{Code: "created", GroupCode: "desk", Blocked: true, BlockReason: "operator"}
			if withCurrency {
				account.Currency = "USD"
			}
			created, err := n.CreateAccount(ctx, NewMutationKey(), account, testCaller, domain.MissingAssetReject)
			if err != nil {
				t.Fatal(err)
			}
			if !realm.committed || ctx.Err() == nil {
				t.Fatal("account store did not cancel request after commit")
			}
			assertFakeAccountGroup(t, eng, created.Code, account.GroupCode)
			assertFakeOrderBlock(t, eng, created.Code, true, account.BlockReason)
			source, err := eng.AccountID(created.Code)
			if err != nil {
				t.Fatal(err)
			}
			// Currency probes need an unblocked account to observe a new block.
			eng.administrativeDriver().Accounts().Unblock(source)
			if withCurrency {
				assertFakeEffectiveCurrency(t, eng, created.Code, account.Currency)
			} else {
				assertFakeNoEffectiveCurrency(t, eng, created.Code, "USD")
			}
			stored, found, err := realm.GetAccount(context.Background(), created.Code)
			if err != nil || !found || stored.Currency != account.Currency || stored.GroupCode != account.GroupCode || !stored.Blocked {
				t.Fatalf("stored account = %+v, found %v, err %v", stored, found, err)
			}
			rows, err := n.ListAudit(context.Background(), 1)
			if err != nil || len(rows) != 1 || rows[0].Action != domain.AuditActionCreateAccount {
				t.Fatalf("create audit = %+v, err %v", rows, err)
			}
		})
	}
}

func TestLocalNode_EnsuredGroupSurvivesRequestCancellation(t *testing.T) {
	for _, operation := range []string{"notes", "block", "membership"} {
		t.Run(operation, func(t *testing.T) {
			n, inner := newTestNode(t, newFakeEngine())
			if _, err := n.CreateAccount(context.Background(), NewMutationKey(), domain.Account{Code: "member"}, testCaller, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(auth.ContextWithCaller(context.Background(), testCaller))
			defer cancel()
			realm := &cancelMutationRealm{RealmStore: inner, operation: "CreateGroup", cancel: cancel}
			n.realm = realm
			var err error
			var action domain.AuditAction
			switch operation {
			case "notes":
				action = domain.AuditActionSetGroupNotes
				_, err = n.SetGroupNotes(ctx, NewMutationKey(), "created-group", "note", testCaller)
			case "block":
				action = domain.AuditActionBlockGroup
				_, err = n.SetGroupBlocked(ctx, NewMutationKey(), "created-group", true, "reason", testCaller)
			case "membership":
				action = domain.AuditActionSetGroup
				_, err = n.SetAccountGroup(ctx, NewMutationKey(), "member", "created-group", domain.MissingAccountReject, testCaller)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !realm.committed || ctx.Err() == nil {
				t.Fatal("group creation did not cancel request")
			}
			group, found, err := inner.GetGroup(context.Background(), "created-group")
			if err != nil || !found {
				t.Fatalf("group found=%v err=%v", found, err)
			}
			if operation == "notes" && group.Notes != "note" {
				t.Fatalf("notes=%q", group.Notes)
			}
			if operation == "block" && !group.Blocked {
				t.Fatal("group not blocked")
			}
			eng := n.currentEngine().(*fakeEngine)
			if eng.groupResolverIDs[group.Code] != group.EngineGroupID {
				t.Fatalf("group resolver=%v, stored=%+v", eng.groupResolverIDs, group)
			}
			if operation == "membership" {
				assertFakeAccountGroup(t, n.currentEngine().(*fakeEngine), "member", "created-group")
			}
			rows, err := n.ListAudit(context.Background(), 1)
			if err != nil || len(rows) != 1 || rows[0].Action != action || rows[0].Group != "created-group" || rows[0].Actor != testCaller.Principal || rows[0].Source != testCaller.Source || realm.auditCaller != testCaller {
				t.Fatalf("group audit=%+v err=%v caller=%+v", rows, err, realm.auditCaller)
			}
		})
	}
}

func TestLocalNode_CreateGroupRuntimeSurvivesRequestCancellation(t *testing.T) {
	eng := newFakeEngine()
	n, inner := newTestNode(t, eng)
	ctx, cancel := context.WithCancel(auth.ContextWithCaller(context.Background(), testCaller))
	defer cancel()
	realm := &cancelMutationRealm{RealmStore: inner, operation: "CreateGroup", cancel: cancel}
	n.realm = realm
	created, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
		Code: "desk", Currency: "USD", Blocked: true, BlockReason: "operator",
	}, testCaller, domain.MissingAssetReject)
	if err != nil {
		t.Fatal(err)
	}
	if !realm.committed || ctx.Err() == nil {
		t.Fatal("group store did not cancel request after commit")
	}
	stored, found, err := inner.GetGroup(context.Background(), created.Code)
	if err != nil || !found || stored != created || eng.groupResolverIDs[created.Code] != created.EngineGroupID {
		t.Fatalf("stored group=%+v created=%+v found=%v err=%v resolver=%v", stored, created, found, err, eng.groupResolverIDs)
	}
	rows, err := n.ListAudit(context.Background(), 1)
	if err != nil || len(rows) != 1 || rows[0].Action != domain.AuditActionCreateGroup || rows[0].Group != created.Code || realm.auditCaller != testCaller {
		t.Fatalf("create group audit=%+v err=%v caller=%+v", rows, err, realm.auditCaller)
	}
	if _, err := n.CreateAccount(context.WithoutCancel(ctx), NewMutationKey(), domain.Account{Code: "member", GroupCode: created.Code}, testCaller, domain.MissingAssetReject); err != nil {
		t.Fatal(err)
	}
	assertFakeAccountGroup(t, eng, "member", created.Code)
	assertFakeOrderBlock(t, eng, "member", true, "operator")
	if _, err := n.SetGroupBlocked(context.WithoutCancel(ctx), NewMutationKey(), created.Code, false, "", testCaller); err != nil {
		t.Fatal(err)
	}
	assertFakeEffectiveCurrency(t, eng, "member", "USD")
}

func TestLocalNode_AutoCreatedAccountSurvivesRequestCancellation(t *testing.T) {
	eng := newFakeEngine()
	n, inner := newTestNode(t, eng)
	ctx, cancel := context.WithCancel(auth.ContextWithCaller(context.Background(), testCaller))
	defer cancel()
	realm := &cancelMutationRealm{RealmStore: inner, operation: "CreateAccount", cancel: cancel}
	n.realm = realm
	_, err := n.SetAccountBlocked(ctx, NewMutationKey(), "missing", true, "reason", domain.MissingAccountCreate, testCaller)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("block after automatic account creation = %v", err)
	}
	account, found, readErr := inner.GetAccount(context.Background(), "missing")
	if readErr != nil || !found || eng.accountResolverIDs["missing"] != account.EngineAccountID {
		t.Fatalf("auto-created account=%+v found=%v err=%v resolver=%v", account, found, readErr, eng.accountResolverIDs)
	}
	if !realm.committed || ctx.Err() == nil {
		t.Fatal("automatic creation did not cancel request")
	}
	rows, err := n.ListAudit(context.Background(), 1)
	if err != nil || len(rows) != 1 || rows[0].Action != domain.AuditActionCreateAccount || realm.auditCaller != testCaller {
		t.Fatalf("automatic creation audit=%+v err=%v caller=%+v", rows, err, realm.auditCaller)
	}
	row := rows[0]
	if row.Account != "missing" || row.Actor != testCaller.Principal || row.Source != testCaller.Source {
		t.Fatalf("automatic creation audit identity = %+v", row)
	}
}

func TestLocalNode_AutoCreatedAssetSurvivesRequestCancellation(t *testing.T) {
	eng := newFakeEngine()
	n, inner := newTestNode(t, eng)
	ctx, cancel := context.WithCancel(auth.ContextWithCaller(context.Background(), testCaller))
	defer cancel()
	realm := &cancelMutationRealm{RealmStore: inner, operation: "CreateAsset", cancel: cancel}
	n.realm = realm
	_, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{Code: "missing", Currency: "GOLD"}, testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("account after automatic asset creation = %v", err)
	}
	asset, found, readErr := inner.GetAsset(context.Background(), "GOLD")
	if readErr != nil || !found || eng.assetResolverIDs["GOLD"] != asset.EngineAssetID {
		t.Fatalf("auto-created asset=%+v found=%v err=%v resolver=%v", asset, found, readErr, eng.assetResolverIDs)
	}
	if !realm.committed || ctx.Err() == nil {
		t.Fatal("automatic creation did not cancel request")
	}
	rows, err := n.ListAudit(context.Background(), 1)
	if err != nil || len(rows) != 1 || rows[0].Action != domain.AuditActionCreateAsset || realm.auditCaller != testCaller {
		t.Fatalf("automatic creation audit=%+v err=%v caller=%+v", rows, err, realm.auditCaller)
	}
	row := rows[0]
	if row.Asset != "GOLD" || row.Actor != testCaller.Principal || row.Source != testCaller.Source {
		t.Fatalf("automatic creation audit identity = %+v", row)
	}
}

func TestLocalNode_RenameAuditBatchSurvivesRequestCancellation(t *testing.T) {
	for _, operation := range []string{"UpdateAccount", "UpdateGroup", "UpdateAsset"} {
		t.Run(operation, func(t *testing.T) {
			n, inner := newTestNode(t, newFakeEngine())
			if _, err := n.CreateAccount(context.Background(), NewMutationKey(), domain.Account{Code: "old"}, testCaller, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			if _, err := n.CreateGroup(context.Background(), NewMutationKey(), domain.AccountGroup{Code: "old"}, testCaller, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			if _, err := n.CreateAsset(context.Background(), NewMutationKey(), domain.Asset{Code: "old"}, testCaller); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(auth.ContextWithCaller(context.Background(), testCaller))
			defer cancel()
			realm := &cancelMutationRealm{RealmStore: inner, operation: operation, cancel: cancel}
			n.realm = realm
			var err error
			switch operation {
			case "UpdateAccount":
				_, err = n.UpdateAccount(ctx, NewMutationKey(), "old", domain.Account{Code: "new"}, testCaller)
			case "UpdateGroup":
				_, err = n.UpdateGroup(ctx, NewMutationKey(), "old", domain.AccountGroup{Code: "new"}, testCaller)
			case "UpdateAsset":
				_, err = n.UpdateAsset(ctx, NewMutationKey(), "old", domain.Asset{Code: "new"}, testCaller)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !realm.committed || ctx.Err() == nil {
				t.Fatal("rename did not cancel request")
			}
			eng := n.currentEngine().(*fakeEngine)
			switch operation {
			case "UpdateAccount":
				value, found, err := inner.GetAccount(context.Background(), "new")
				_, oldFound, oldErr := inner.GetAccount(context.Background(), "old")
				_, oldEngine := eng.accountResolverIDs["old"]
				if err != nil || oldErr != nil || !found || oldFound || oldEngine || eng.accountResolverIDs["new"] != value.EngineAccountID {
					t.Fatalf("account rename: stored=%+v found=%v oldFound=%v err=%v oldErr=%v resolver=%v", value, found, oldFound, err, oldErr, eng.accountResolverIDs)
				}
			case "UpdateGroup":
				value, found, err := inner.GetGroup(context.Background(), "new")
				_, oldFound, oldErr := inner.GetGroup(context.Background(), "old")
				_, oldEngine := eng.groupResolverIDs["old"]
				if err != nil || oldErr != nil || !found || oldFound || oldEngine || eng.groupResolverIDs["new"] != value.EngineGroupID {
					t.Fatalf("group rename: stored=%+v found=%v oldFound=%v err=%v oldErr=%v resolver=%v", value, found, oldFound, err, oldErr, eng.groupResolverIDs)
				}
			case "UpdateAsset":
				value, found, err := inner.GetAsset(context.Background(), "new")
				_, oldFound, oldErr := inner.GetAsset(context.Background(), "old")
				_, oldEngine := eng.assetResolverIDs["old"]
				if err != nil || oldErr != nil || !found || oldFound || oldEngine || eng.assetResolverIDs["new"] != value.EngineAssetID {
					t.Fatalf("asset rename: stored=%+v found=%v oldFound=%v err=%v oldErr=%v resolver=%v", value, found, oldFound, err, oldErr, eng.assetResolverIDs)
				}
			}
			rows, err := n.ListAudit(context.Background(), 2)
			if err != nil || len(rows) != 2 {
				t.Fatalf("rows=%+v err=%v", rows, err)
			}
			seen := map[string]bool{}
			for _, row := range rows {
				code := row.Account.String()
				action := domain.AuditActionUpdateAccount
				switch operation {
				case "UpdateGroup":
					code = row.Group
					action = domain.AuditActionUpdateGroup
				case "UpdateAsset":
					code = row.Asset
					action = domain.AuditActionUpdateAsset
				}
				seen[code] = true
				if row.Action != action || row.Actor != testCaller.Principal || row.Source != testCaller.Source {
					t.Fatalf("rename audit=%+v", row)
				}
			}
			if !seen["old"] || !seen["new"] || realm.auditCaller != testCaller {
				t.Fatalf("codes=%v caller=%+v", seen, realm.auditCaller)
			}
		})
	}
}

func TestLocalNode_PolicyChangeSurvivesRequestCancellation(t *testing.T) {
	for _, operation := range []string{"PutPositionLimit", "PutSpotFundsPnlBoundsLimit"} {
		t.Run(operation, func(t *testing.T) {
			eng := newFakeEngine()
			n, inner := newTestNode(t, eng)
			if _, err := n.CreateAccount(context.Background(), NewMutationKey(), domain.Account{Code: "account"}, testCaller, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			builds := 0
			n.build = func(snapshot engine.Snapshot) (engine.Engine, error) {
				builds++
				return fakeBuild(newFakeEngine(), new(engine.Snapshot))(snapshot)
			}
			ctx, cancel := context.WithCancel(auth.ContextWithCaller(context.Background(), testCaller))
			defer cancel()
			realm := &cancelMutationRealm{RealmStore: inner, operation: operation, cancel: cancel}
			n.realm = realm
			position := domain.LimitPosition{Mode: domain.RuleModeReject, Scope: domain.ScopeAccountAsset, Account: "account", Asset: "AAPL", MaxPosition: "100"}
			bound := domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject, Axis: domain.SpotFundsPnlAxisRealized, Scope: domain.ScopeGlobal, Currency: "USD", LowerBound: "-100"}
			var mutationErr error
			if operation == "PutPositionLimit" {
				_, _, mutationErr = n.PutPositionLimit(ctx, NewMutationKey(), position, domain.LimitWriteReplace, domain.MissingAccountReject, testCaller, domain.MissingAssetReject)
			} else {
				_, _, mutationErr = n.PutSpotFundsPnlBoundsLimit(ctx, NewMutationKey(), bound, domain.LimitWriteReplace, domain.MissingAccountReject, testCaller)
			}
			if mutationErr != nil {
				t.Errorf("committed policy change: %v", mutationErr)
			}
			if !realm.committed || !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatal("barrier write did not cancel its request after commit")
			}
			if builds != 0 || n.currentEngine() != eng {
				t.Errorf("rebuilds=%d, engine changed=%v", builds, n.currentEngine() != eng)
			}
			if operation == "PutPositionLimit" {
				stored, err := inner.ListPositionLimits(context.Background(), "")
				if err != nil || !reflect.DeepEqual(stored, []domain.LimitPosition{position}) {
					t.Errorf("stored positions=%+v err=%v", stored, err)
				}
				if len(eng.configureCalls) != 1 || eng.configureCalls[0].policy != domain.PolicyPositionLimit || !reflect.DeepEqual(eng.configureCalls[0].limits.PositionLimits, []domain.LimitPosition{position}) {
					t.Errorf("engine configuration=%+v", eng.configureCalls)
				}
			} else {
				stored, err := inner.ListSpotFundsPnlBoundsLimits(context.Background(), "")
				if err != nil || !reflect.DeepEqual(stored, []domain.LimitSpotFundsPnlBounds{bound}) {
					t.Errorf("stored bounds=%+v err=%v", stored, err)
				}
				if len(eng.configureCalls) != 1 || eng.configureCalls[0].policy != domain.PolicySpotFundsPnlBoundsKillSwitch || !reflect.DeepEqual(eng.configureCalls[0].limits.SpotFundsPnlBoundsLimits, []domain.LimitSpotFundsPnlBounds{bound}) {
					t.Errorf("engine configuration=%+v", eng.configureCalls)
				}
			}
			rows, err := inner.ListAudit(context.Background(), 1)
			if err != nil || len(rows) != 1 || rows[0].Action != domain.AuditActionSetLimit || rows[0].Actor != testCaller.Principal || rows[0].Source != testCaller.Source || realm.auditCaller != testCaller {
				t.Errorf("policy audit=%+v err=%v caller=%+v", rows, err, realm.auditCaller)
			}
		})
	}
}
