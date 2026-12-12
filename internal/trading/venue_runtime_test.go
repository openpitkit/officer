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

package trading

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/officer/internal/store/sqlite"
	"go.openpit.dev/officer/signing"
)

type venueRuntime struct {
	t        *testing.T
	ctx      context.Context
	caller   domain.Caller
	dbPath   string
	st       store.Store
	realm    store.RealmStore
	n        node.Node
	service  *backend.Service
	runtime  *fwtrading.Runtime
	registry *fwtrading.Registry
	dest     domain.TradingDestination
}

func newVenueRuntime(t *testing.T, ctx context.Context) *venueRuntime {
	return &venueRuntime{t: t, ctx: ctx,
		caller: domain.Caller{Principal: domain.PrincipalOperator, Source: domain.SourceAPI},
		dbPath: t.TempDir() + "/officer.db?_pragma=journal_mode(MEMORY)&_pragma=synchronous(OFF)"}
}

func (h *venueRuntime) must(err error) {
	h.t.Helper()
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *venueRuntime) openVenue(provider fwtrading.Provider) {
	h.t.Helper()
	var err error
	h.registry = fwtrading.NewRegistry()
	h.must(h.registry.Register(provider))
	h.st, err = sqlite.New(h.dbPath, domain.DefaultRealm)
	h.must(err)
	h.must(h.st.BindExecutionPolicyProviders(h.registry.SupportsExecutionPolicy))
	h.must(h.st.Migrate(h.ctx))
	h.n, _, err = node.NewLocalNode(h.ctx, domain.DefaultRealm, h.st, engine.NewOpenPitEngineBuildFunc(), func(err error) { h.t.Errorf("fatal node shutdown: %v", err) })
	h.must(err)
	h.realm, err = h.st.ForRealm(h.ctx, domain.DefaultRealm)
	h.must(err)
	signer, err := signing.New(h.ctx, h.realm)
	h.must(err)
	h.service, err = backend.New(h.n, nil, signer, engine.LockSettlementPrice)
	h.must(err)
}

func (h *venueRuntime) configureDesk(connection domain.TradingConnection, base, symbol, route string, balances map[string]string) domain.TradingConnection {
	h.t.Helper()
	_, err := h.n.CreateAccount(h.ctx, node.NewMutationKey(), domain.Account{Code: "desk", Currency: "USD"}, h.caller, domain.MissingAssetCreate)
	h.must(err)
	_, err = h.n.CreateAsset(h.ctx, node.NewMutationKey(), domain.Asset{Code: base}, h.caller)
	h.must(err)
	for asset, amount := range balances {
		id, err := domain.NewExternalID()
		h.must(err)
		funding, err := h.n.ApplyAdjustment(h.ctx, node.NewMutationKey(), "desk", id, domain.AdjustmentRequest{
			Type: domain.AdjustmentTypeDeposit, Asset: asset, AverageEntryPrice: "1", RealizedPnl: "0",
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: amount},
		}, domain.MissingAccountReject, h.caller, domain.MissingAssetCreate)
		h.must(err)
		if funding.Accepted == nil {
			h.t.Fatalf("funding %s rejected: %+v", asset, funding)
		}
	}
	connection, err = h.realm.CreateTradingConnection(h.ctx, connection)
	h.must(err)
	h.must(h.realm.UpsertTradingInstrument(h.ctx, domain.TradingInstrument{Connection: connection.ExternalID, ExternalSymbol: symbol, BaseAsset: base, QuoteAsset: "USD", Enabled: true}))
	h.must(h.realm.PutTradingAccess(h.ctx, domain.TradingAccess{Account: "desk", Connection: connection.ExternalID}))
	h.dest = domain.TradingDestination{Connection: connection.ExternalID, Route: route}
	return connection
}

func (h *venueRuntime) unexpectedFee(context.Context, domain.ExternalID, string, string) error {
	h.t.Error("unexpected unlinked fee")
	return errors.New("unexpected unlinked fee")
}

func (h *venueRuntime) startVenue(observe func(domain.ExecutionReportInput), skipped fwtrading.FeeSkipSink) {
	h.t.Helper()
	service := h.service
	var err error
	h.runtime, err = fwtrading.NewRuntime(h.registry, h.realm, nil, func(ctx context.Context, in domain.ExecutionReportInput) error {
		if observe != nil {
			observe(in)
		}
		_, _, err := service.ApplyExecutionReport(auth.ContextWithCaller(ctx, auth.SystemCaller()), in)
		return err
	}, func(context.Context, domain.AccountID, domain.ExternalID, domain.AdjustmentRequest) error {
		h.t.Error("unexpected separate fee adjustment")
		return errors.New("unexpected fee adjustment")
	}, skipped, func(ctx context.Context, account domain.AccountID, reason string) error {
		_, err := service.BlockAccount(auth.ContextWithCaller(ctx, auth.SystemCaller()), account, reason, domain.MissingAccountReject)
		return err
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.must(err)
	h.must(h.runtime.Start(auth.ContextWithCaller(h.ctx, h.caller)))
}

func (h *venueRuntime) mark(symbol, price string) {
	h.t.Helper()
	asset := func(code string) domain.Asset {
		value, found, err := h.realm.GetAsset(h.ctx, code)
		h.must(err)
		if !found {
			h.t.Fatalf("%s missing", code)
		}
		return value
	}
	h.must(h.n.CurrentMarketDataSink().Push(marketdata.QuoteUpdate{Base: asset(symbol).EngineAssetID, Quote: asset("USD").EngineAssetID, AsOf: time.Now(), Mark: price, Bid: price, Ask: price}))
}

func (h *venueRuntime) close() {
	if h.runtime != nil {
		h.runtime.Stop()
		h.runtime = nil
	}
	if h.n != nil {
		h.must(h.n.Close())
		h.n = nil
	}
	if h.st != nil {
		h.must(h.st.Close())
		h.st = nil
	}
}
