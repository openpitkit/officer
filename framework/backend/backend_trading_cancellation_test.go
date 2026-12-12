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

package backend

import (
	"context"
	"reflect"
	"testing"

	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/trading"
)

type scopeGrantCancellationNode struct {
	*tradingTestNode
	cancel             context.CancelFunc
	grantContextCaller domain.Caller
}

func (n *scopeGrantCancellationNode) CreateTradingConnection(ctx context.Context, key node.MutationKey, connection domain.TradingConnection, caller domain.Caller) (domain.TradingConnection, error) {
	if err := ctx.Err(); err != nil {
		return domain.TradingConnection{}, err
	}
	created, err := n.tradingTestNode.CreateTradingConnection(ctx, key, connection, caller)
	if err == nil {
		n.cancel()
	}
	return created, err
}

func (n *scopeGrantCancellationNode) SetTradingConnectionEnabled(ctx context.Context, key node.MutationKey, id domain.ExternalID, enabled bool, caller domain.Caller) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := n.tradingTestNode.SetTradingConnectionEnabled(ctx, key, id, enabled, caller)
	if err == nil {
		n.cancel()
	}
	return err
}

func (n *scopeGrantCancellationNode) GetTradingConnection(ctx context.Context, id domain.ExternalID) (domain.TradingConnection, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.TradingConnection{}, false, err
	}
	return n.tradingTestNode.GetTradingConnection(ctx, id)
}

func (n *scopeGrantCancellationNode) PutTradingAccess(ctx context.Context, key node.MutationKey, access domain.TradingAccess, requireFeeAccount bool, caller domain.Caller) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	contextCaller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	n.grantContextCaller = contextCaller
	return n.tradingTestNode.PutTradingAccess(ctx, key, access, requireFeeAccount, caller)
}

func TestTradingScopeGrantSurvivesRequestCancellation(t *testing.T) {
	for _, operation := range []string{"create disabled", "create enabled", "enable"} {
		t.Run(operation, func(t *testing.T) {
			caller := tradingTestOperators["panel"]
			ctx, cancel := context.WithCancel(auth.ContextWithCaller(context.Background(), caller))
			defer cancel()
			n := &scopeGrantCancellationNode{tradingTestNode: &tradingTestNode{}, cancel: cancel}
			rt := &tradingTestRuntime{identity: "venue-1", providers: []trading.Provider{{Type: "venue", Title: "Venue", UnlinkedFees: true}}}
			s, err := New(n, nil, nil, testLockSettlementPrice, WithTradingRuntime(rt), WithAccountScope(fixedAccountScope{account: "acct-1"}))
			if err != nil {
				t.Fatal(err)
			}
			stored := tradingTestConnection()
			stored.Enabled = operation == "create enabled"
			if operation == "enable" {
				n.connections = []domain.TradingConnection{stored}
				err = s.SetTradingConnectionEnabled(ctx, stored.ExternalID.String(), true, false)
			} else {
				stored, err = s.CreateTradingConnection(ctx, stored, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			if ctx.Err() == nil {
				t.Fatal("connection write did not cancel request")
			}
			want := []domain.TradingAccess{{Account: "acct-1", Connection: stored.ExternalID}}
			if !reflect.DeepEqual(n.access, want) {
				t.Fatalf("access = %+v, want %+v", n.access, want)
			}
			if n.grantContextCaller != caller || n.callers[len(n.callers)-1] != auth.SystemCaller() {
				t.Fatalf("grant context caller = %+v, callers = %+v", n.grantContextCaller, n.callers)
			}
			wantRestarts := 1
			if operation == "create disabled" {
				wantRestarts = 0
			}
			if rt.restarts != wantRestarts {
				t.Fatalf("restarts = %d, want %d", rt.restarts, wantRestarts)
			}
		})
	}
}
