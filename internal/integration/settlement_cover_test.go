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
	"reflect"
	"testing"
	"time"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/node"
)

func TestSettlementAssetCoverPersists(t *testing.T) {
	ctx, caller := systemCtx(), auth.SystemCaller()
	path := filepath.Join(t.TempDir(), "settlement.db")
	build := engine.NewOpenPitEngineBuildFunc()
	var live fwengine.Engine
	capture := func(s fwengine.Snapshot) (fwengine.Engine, error) {
		e, err := build(s)
		if err == nil {
			live = e
		}
		return e, err
	}
	var fatal error
	onFatal := func(err error) { fatal = err }
	n, r := newLocalNodeAtOnFatal(t, path, capture, onFatal)
	for _, code := range []string{"USD", "AAPL", "EUR"} {
		if _, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: code}, caller); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk", Currency: "USD"}, caller, domain.MissingAssetReject); err != nil {
		t.Fatal(err)
	}
	if _, err := n.SetSpotFundsLimitMode(ctx, node.NewMutationKey(), domain.SpotFundsLimitModeTrackOnly, caller); err != nil {
		t.Fatal(err)
	}
	for _, req := range []domain.AdjustmentRequest{
		{Type: domain.AdjustmentTypeCorrection, Asset: "AAPL", Balance: adjustmentAmount(domain.AdjustmentModeAbsolute, "-2"), AverageEntryPrice: "100",
			ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "USD", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "200"}}},
		{Type: domain.AdjustmentTypeCorrection, Asset: "EUR", Balance: adjustmentAmount(domain.AdjustmentModeAbsolute, "2"), AverageEntryPrice: "90"},
	} {
		out, err := n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", req, domain.MissingAccountReject, caller, domain.MissingAssetReject)
		if err != nil || out.Accepted == nil {
			t.Fatalf("seed %s: %+v %v", req.Asset, out, err)
		}
	}
	base, ok, err := r.GetAsset(ctx, "AAPL")
	if err != nil || !ok {
		t.Fatalf("AAPL: %+v %v", base, err)
	}
	quote, ok, err := r.GetAsset(ctx, "USD")
	if err != nil || !ok {
		t.Fatalf("USD: %+v %v", quote, err)
	}
	if err := n.CurrentMarketDataSink().Push(marketdata.QuoteUpdate{
		Base: base.EngineAssetID, Quote: quote.EngineAssetID, Mark: "90", Bid: "90", Ask: "90", AsOf: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	o, err := n.SubmitOrder(ctx, node.NewMutationKey(), domain.Order{
		Account: "desk", BaseAsset: "EUR", QuoteAsset: "AAPL", Side: domain.OrderSideSell,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "1",
	}, domain.MissingAccountReject, caller, nil)
	if err != nil || o.Status != domain.OrderStatusCommitted {
		t.Fatalf("submit: %+v %v", o, err)
	}
	result, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
		Order: o.ExternalID, FillQuantity: "1", FillPrice: "1", LeavesQuantity: "0", OrderStatus: domain.OrderStatusFilled,
	}, caller)
	if err != nil || fatal != nil || len(result.Blocks) != 0 {
		t.Fatalf("settlement cover: result=%+v err=%v fatal=%v", result, err, fatal)
	}
	check := func(stage string) {
		t.Helper()
		if fatal != nil || !live.Running() {
			t.Fatalf("%s: fatal=%v running=%v", stage, fatal, live.Running())
		}
		b, ok, err := r.GetBalance(ctx, "desk", "AAPL")
		// 1/2 of 200 = 100 USD; (100-90)*1 = 10 USD P&L.
		want := []domain.ShortProceeds{{Currency: "USD", Amount: "100", CostBasis: "100"}}
		if err != nil || !ok || b.Available != "-1" || b.Held != "0" || b.Incoming != "0" ||
			b.AverageEntryPrice != "100" || b.RealizedPnl != "10" || b.RealizedPnlHaltReason != "" || !reflect.DeepEqual(b.ShortProceeds, want) {
			t.Fatalf("%s stored AAPL: %+v %v", stage, b, err)
		}
		requireSpotBalance(t, n, "USD", "100", "0", "0")
		requireSpotBalance(t, n, "EUR", "1", "0", "0")
		a, ok, err := r.GetAccount(ctx, "desk")
		if err != nil || !ok || a.Pnl != "10" || a.PnlHaltReason != "" {
			t.Fatalf("%s account: %+v %v", stage, a, err)
		}
		detail, err := n.GetOrder(ctx, o.ExternalID)
		if err != nil || detail.Order.Status != domain.OrderStatusFilled || len(detail.Trades) != 1 ||
			detail.Trades[0].Quantity != "1" || detail.Trades[0].Price != "1" {
			t.Fatalf("%s fill: %+v %v", stage, detail, err)
		}
		fills := 0
		for _, event := range detail.Events {
			if event.Type == domain.OrderEventFill {
				fills++
				if event.Payload.FillQuantity != "1" || event.Payload.FillPrice != "1" {
					t.Fatalf("%s fill event: %+v", stage, event)
				}
			}
		}
		if fills != 1 {
			t.Fatalf("%s: %d fill events", stage, fills)
		}
	}
	check("settled")
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	n, r = newLocalNodeAtOnFatal(t, path, capture, onFatal)
	check("reopened")
}
