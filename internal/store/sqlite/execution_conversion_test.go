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

package sqlite

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/app"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	"go.openpit.dev/officer/framework/node"
	fwsigning "go.openpit.dev/officer/framework/signing"
	"go.openpit.dev/officer/framework/store"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
	"go.openpit.dev/officer/httpapi"
	"go.openpit.dev/officer/internal/polltest"
	"go.openpit.dev/officer/internal/trading"
	"go.openpit.dev/officer/signing"
)

func executionConversionMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func releasedExecutionArchive(t *testing.T) backup.Archive {
	t.Helper()
	id, err := domain.NewExternalID()
	executionConversionMust(t, err)
	rules := json.RawMessage(`[{"mask":{"baseAsset":"AAPL","quoteAsset":"USD"},"mode":"execute","priceVariant":"normal"}]`)
	return backup.Archive{
		CredentialForm: backup.CredentialFormPlaintext,
		Manifest: backup.Manifest{FormatVersion: 7, Source: "Officer 0.4.0",
			Realm:    backup.RealmLabel{Code: string(domain.DefaultRealm)},
			Sections: backup.AllSections},
		Data: backup.Data{
			Settings: []backup.SettingEntry{{Key: domain.SettingKeyNoESign, Value: "1"}},
			Assets:   []backup.Asset{{Code: "AAPL"}, {Code: "USD"}},
			Accounts: []backup.Account{{Code: "desk", Currency: "USD"}},
			Balances: []backup.Balance{
				{Account: "desk", Asset: "USD", Available: "1000", Held: "0", Incoming: "0", AverageEntryPrice: "1", RealizedPnl: "0", UpdatedAt: time.Now().UTC()},
				{Account: "desk", Asset: "AAPL", Available: "0", Held: "0", Incoming: "0", AverageEntryPrice: "100", RealizedPnl: "0", UpdatedAt: time.Now().UTC()},
			},
			TradingConnections: []backup.TradingConnection{{ExternalID: id,
				Provider: "test", Label: "Saved desk", Mode: domain.TradingModePaper,
				VenueIdentity: "test:abcdefghijklmnopqrstuv", Credentials: []byte("{}"),
				Enabled: true, FeeAccount: "desk"}},
			TradingInstruments: []backup.TradingInstrument{{Connection: id, ExternalSymbol: "opaque",
				BaseAsset: "AAPL", QuoteAsset: "USD", Enabled: true}},
			TradingAccess:         []backup.TradingAccess{{Connection: id, Account: "desk"}},
			TestExecutionPolicies: []backup.TestExecutionPolicy{{Connection: id, Revision: 9, Rules: rules}},
		},
	}
}

func seedReleasedExecutionDatabase(t *testing.T, path string, archive backup.Archive) {
	t.Helper()
	st := openSQLiteStoreForTest(t, path)
	applyReleasedSchema(t, st, 3)
	db, ctx := st.currentDB(), t.Context()
	_, err := db.ExecContext(ctx, `
		INSERT INTO asset (id, code) VALUES (1, 'AAPL'), (2, 'USD');
		INSERT INTO account (id, code, currency_asset_id) VALUES (1, 'desk', 2);`)
	executionConversionMust(t, err)
	for _, setting := range archive.Data.Settings {
		_, err := db.ExecContext(ctx, `INSERT INTO setting (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, setting.Key, setting.Value)
		executionConversionMust(t, err)
	}
	for _, balance := range archive.Data.Balances {
		_, err := db.ExecContext(ctx, `INSERT INTO balance
			(account_id, asset_id, available, held, incoming, average_entry_price, realized_pnl, updated_at)
			SELECT 1, id, ?, ?, ?, ?, ?, ? FROM asset WHERE code = ?`,
			balance.Available, balance.Held, balance.Incoming, balance.AverageEntryPrice,
			balance.RealizedPnl, balance.UpdatedAt.Format(time.RFC3339Nano), balance.Asset)
		executionConversionMust(t, err)
	}
	connection := archive.Data.TradingConnections[0]
	_, err = db.ExecContext(ctx, `INSERT INTO trading_connection
		(id, external_id, provider, label, mode, venue_identity, credentials, enabled, fee_account_id)
		VALUES (1, ?, ?, ?, ?, ?, ?, 1, 1)`, connection.ExternalID.Bytes(),
		connection.Provider, connection.Label, connection.Mode, connection.VenueIdentity, connection.Credentials)
	executionConversionMust(t, err)
	_, err = db.ExecContext(ctx, `
		INSERT INTO trading_instrument
			(connection_id, external_symbol, base_asset_id, quote_asset_id, enabled)
			VALUES (1, 'opaque', 1, 2, 1);
		INSERT INTO trading_access (account_id, connection_id, venue_account) VALUES (1, 1, '');`)
	executionConversionMust(t, err)
	policy := archive.Data.TestExecutionPolicies[0]
	_, err = db.ExecContext(ctx, `INSERT INTO trading_test_policy (connection_id, revision, rules)
		VALUES (1, ?, ?)`, policy.Revision, string(policy.Rules))
	executionConversionMust(t, err)
	executionConversionMust(t, st.Close())
}

func executionConversionApp(t *testing.T, path string) (*app.App, store.RealmStore, context.Context) {
	t.Helper()
	ctx := auth.ContextWithCaller(t.Context(), domain.Caller{Principal: domain.PrincipalOperator, Source: domain.SourceAPI})
	builder := app.NewBuilder()
	builder.SetStoreFactory(func() (store.Store, error) { return New(path, domain.DefaultRealm) })
	var realm store.RealmStore
	builder.SetNodeBuilder(func(ctx context.Context, st store.Store, fatal app.FatalShutdownHook, options ...node.LocalOption) (node.Node, fwengine.Engine, error) {
		var err error
		realm, err = st.ForRealm(ctx, domain.DefaultRealm)
		if err != nil {
			return nil, nil, err
		}
		return node.NewLocalNode(ctx, domain.DefaultRealm, st, engine.NewOpenPitEngineBuildFunc(), fatal, append(options, node.WithBalanceSeedCheck(engine.CheckBalanceSeed))...)
	})
	builder.SetSigningFactory(func(st store.RealmStore) (fwsigning.Service, error) { return signing.New(ctx, st) })
	builder.SetServiceFactory(func(_ context.Context, n node.Node, md backend.MarketDataRuntime, rt backend.TradingRuntime,
		signer fwsigning.Service, _ *marketdata.Registry, _ *frameworkmcp.ToolRegistry) (backend.ControlPlane, error) {
		return backend.New(n, md, signer, engine.LockSettlementPrice, backend.WithTradingRuntime(rt))
	})
	builder.SetAuthorizer(httpx.AllowAll{})
	builder.SetCallerResolver(func(*http.Request) (domain.Caller, error) {
		return domain.Caller{Principal: domain.PrincipalOperator, Source: domain.SourceAPI}, nil
	})
	builder.SetRouteConfigBuilder(func(svc backend.ControlPlane, logs httpx.LogSource) app.RouteConfig {
		return httpapi.RouteConfig(svc, logs, nil)
	})
	executionConversionMust(t, builder.RegisterTradingProvider(trading.ExecutionProvider()))
	application, err := builder.Build(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), func(err error) { t.Errorf("fatal app shutdown: %v", err) })
	executionConversionMust(t, err)
	t.Cleanup(func() { executionConversionMust(t, application.Close()) })
	return application, realm, ctx
}

func TestReleasedExecutionConversionEndToEnd(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"database", "archive"} {
		t.Run(source, func(t *testing.T) {
			archive := releasedExecutionArchive(t)
			path := filepath.Join(t.TempDir(), "officer.db")
			if source == "database" {
				seedReleasedExecutionDatabase(t, path, archive)
			}
			application, realm, ctx := executionConversionApp(t, path)
			if source == "archive" {
				_, err := application.Service().RestoreBackup(ctx, archive, backup.RestoreOptions{
					Scope: backup.Scope{All: true}, Mode: backup.RestoreModeReplaceAll})
				executionConversionMust(t, err)
			}
			connection := archive.Data.TradingConnections[0]
			got, found, err := realm.GetTradingConnection(ctx, connection.ExternalID)
			executionConversionMust(t, err)
			if !found || got.Provider != "execution" || got.Mode != connection.Mode || got.Label != connection.Label ||
				got.VenueIdentity != connection.VenueIdentity || got.Credentials != string(connection.Credentials) ||
				got.Enabled != connection.Enabled || got.FeeAccount != connection.FeeAccount {
				t.Fatalf("converted connection = %+v, found %t", got, found)
			}
			policy, err := realm.GetTestExecutionPolicy(ctx, connection.ExternalID)
			executionConversionMust(t, err)
			mask, err := domain.ParseInstrumentMask("AAPL", "USD")
			executionConversionMust(t, err)
			wantPolicy := domain.TestExecutionPolicyState{Revision: 9, Policy: domain.TestExecutionPolicy{
				Rules: []domain.TestExecutionRule{{Mask: mask, Mode: "execute", PriceVariant: "normal"}}}}
			if !reflect.DeepEqual(policy, wantPolicy) {
				t.Fatalf("converted policy = %+v, want %+v", policy, wantPolicy)
			}
			instruments, err := realm.ListTradingInstruments(ctx, connection.ExternalID)
			executionConversionMust(t, err)
			if len(instruments) != 1 || instruments[0].ExternalSymbol != "opaque" || instruments[0].BaseAsset != "AAPL" ||
				instruments[0].QuoteAsset != "USD" || !instruments[0].Enabled {
				t.Fatalf("converted instruments = %+v", instruments)
			}
			polltest.Until(func() bool {
				status, err := application.Service().GetTrading(ctx)
				executionConversionMust(t, err)
				if len(status.Connections) == 1 && status.Connections[0].Provider == "execution" && status.Connections[0].State == "running" {
					return true
				}
				return false
			})
			id, err := domain.NewExternalID()
			executionConversionMust(t, err)
			result, err := application.Service().SendPaperOrder(ctx, domain.Order{
				ExternalID: id, Account: "desk", BaseAsset: "AAPL", QuoteAsset: "USD",
				Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "2", Price: "100",
			}, backend.SendDestination{Connection: connection.ExternalID, Route: "{}"})
			executionConversionMust(t, err)
			if result.Approval.Verdict != domain.VerdictAccept || result.Send == nil || result.Send.Status != "acknowledged" {
				t.Fatalf("converted connection did not send: %+v", result)
			}
			polltest.Until(func() bool {
				detail, err := application.Service().GetOrder(ctx, id.String())
				executionConversionMust(t, err)
				if detail.Order.Status == domain.OrderStatusFilled {
					if len(detail.Trades) != 1 || detail.Trades[0].Quantity != "2" || detail.Trades[0].Price != "100" {
						t.Fatalf("converted connection fills = %+v", detail.Trades)
					}
					return true
				}
				return false
			})
		})
	}
}
