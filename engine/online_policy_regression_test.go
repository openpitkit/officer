// Copyright The Pit Project Owners. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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

package engine

import (
	"context"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/node"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/officer/internal/store/sqlite"
)

func TestLocalNode_BrokerBarrierRemovalKeepsNativeEngineAndSink(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.New(t.TempDir()+"/officer.db", domain.DefaultRealm)
	if err != nil {
		t.Fatalf("sqlite.New: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.BindExecutionPolicyProviders(fwtrading.NewRegistry().SupportsExecutionPolicy); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	builds := 0
	build := NewOpenPitEngineBuildFunc()
	countingBuild := func(snapshot fwengine.Snapshot) (fwengine.Engine, error) {
		builds++
		return build(snapshot)
	}
	n, _, err := node.NewLocalNode(
		ctx,
		domain.DefaultRealm,
		store,
		countingBuild,
		func(err error) { t.Errorf("unexpected fatal shutdown: %v", err) },
	)
	if err != nil {
		t.Fatalf("NewLocalNode: %v", err)
	}
	t.Cleanup(func() { _ = n.Close() })
	caller := domain.Caller{
		Source:    domain.SourcePanel,
		Principal: domain.PrincipalOperator,
	}

	if _, sink, err := n.PutRateLimit(ctx, node.NewMutationKey(), domain.LimitRate{Mode: domain.RuleModeReject,
		Scope: domain.ScopeBroker, MaxOrders: 100, Window: time.Second,
	}, domain.LimitWriteReplace, domain.MissingAccountCreate, caller, domain.MissingAssetCreate); err != nil || sink == nil {
		t.Fatalf("PutRateLimit first barrier = (sink %T, %v), want one SDK-required rebuild", sink, err)
	}
	if _, sink, err := n.PutRateLimit(ctx, node.NewMutationKey(), domain.LimitRate{Mode: domain.RuleModeReject,
		Scope: domain.ScopeAsset, Asset: "USD", MaxOrders: 50, Window: time.Second,
	}, domain.LimitWriteReplace, domain.MissingAccountCreate, caller, domain.MissingAssetCreate); err != nil || sink != nil {
		t.Fatalf("PutRateLimit asset = (sink %T, %v), want online success", sink, err)
	}
	sinkBefore := n.CurrentMarketDataSink()
	buildsBefore := builds
	if sink, err := n.DeleteLimit(ctx, node.NewMutationKey(), node.LimitTarget{Mode: domain.RuleModeReject,
		Policy: domain.PolicyRateLimit, Scope: domain.ScopeBroker,
	}, caller); err != nil || sink != nil {
		t.Fatalf("DeleteLimit rate broker = (sink %T, %v), want online success", sink, err)
	}
	if builds != buildsBefore || n.CurrentMarketDataSink() != sinkBefore {
		t.Fatal("rate broker removal rebuilt engine or replaced market-data sink")
	}

	if _, sink, err := n.PutOrderSizeLimit(ctx, node.NewMutationKey(), domain.LimitOrderSize{
		Mode:  domain.RuleModeReject,
		Scope: domain.ScopeBroker, MaxQuantity: "100",
	}, domain.LimitWriteReplace, domain.MissingAccountCreate, caller, domain.MissingAssetCreate); err != nil || sink == nil {
		t.Fatalf("PutOrderSizeLimit first barrier = (sink %T, %v), want one SDK-required rebuild", sink, err)
	}
	if _, sink, err := n.PutOrderSizeLimit(ctx, node.NewMutationKey(), domain.LimitOrderSize{
		Mode:  domain.RuleModeReject,
		Scope: domain.ScopeUnderlyingAsset, Asset: "USD", MaxQuantity: "50",
	}, domain.LimitWriteReplace, domain.MissingAccountCreate, caller, domain.MissingAssetCreate); err != nil || sink != nil {
		t.Fatalf("PutOrderSizeLimit asset = (sink %T, %v), want online success", sink, err)
	}
	sinkBefore = n.CurrentMarketDataSink()
	buildsBefore = builds
	if sink, err := n.DeleteLimit(ctx, node.NewMutationKey(), node.LimitTarget{
		Policy: domain.PolicyOrderSizeLimit, Scope: domain.ScopeBroker, Mode: domain.RuleModeReject,
	}, caller); err != nil || sink != nil {
		t.Fatalf("DeleteLimit order-size broker = (sink %T, %v), want online success", sink, err)
	}
	if builds != buildsBefore || n.CurrentMarketDataSink() != sinkBefore {
		t.Fatal("order-size broker removal rebuilt engine or replaced market-data sink")
	}
}
