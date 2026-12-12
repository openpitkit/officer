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
	"fmt"

	"go.openpit.dev/officer/framework/domain"
)

// TradingAccessObserverHost is an optional production composition capability.
// The observer runs synchronously after administrative completion, outside all
// mutation/runtime locks. Transition identities are captured under serialization.
// Observer failures report committed state, and never roll back access.
type TradingAccessObserverHost interface {
	InstallTradingAccessObserver(func(context.Context, domain.Account, domain.Caller) error) error
}

// LiveConnectionsObserverHost attaches an observer for crossings into access
// to two or more live connections, with the same post-commit contract as
// TradingAccessObserverHost.
type LiveConnectionsObserverHost interface {
	InstallLiveConnectionsObserver(func(context.Context, domain.Account, domain.Caller) error) error
}

func (n *localNode) InstallTradingAccessObserver(observer func(context.Context, domain.Account, domain.Caller) error) error {
	return n.installTradingAccessObserver(&n.tradingAccessObserver, observer, "trading access")
}

func (n *localNode) InstallLiveConnectionsObserver(observer func(context.Context, domain.Account, domain.Caller) error) error {
	return n.installTradingAccessObserver(&n.liveConnectionsObserver, observer, "live connections")
}

func (n *localNode) installTradingAccessObserver(target *func(context.Context, domain.Account, domain.Caller) error, observer func(context.Context, domain.Account, domain.Caller) error, name string) error {
	if observer == nil {
		return fmt.Errorf("missing %s observer", name)
	}
	if err := n.beginMutation(); err != nil {
		return err
	}
	defer n.endMutation()
	if *target != nil {
		return fmt.Errorf("%s observer already installed", name)
	}
	*target = observer
	return nil
}

type tradingAccessState struct {
	account      domain.Account
	mixed        bool
	multipleLive bool
}

// captureTradingAccessState is called only with mutate held. Empty selectors
// inspect the realm for restore; grants inspect only their effective subjects.
func (n *localNode) captureTradingAccessState(ctx context.Context, account domain.AccountID, group string) (map[domain.AccountID]tradingAccessState, error) {
	if n.tradingAccessObserver == nil && n.liveConnectionsObserver == nil {
		return nil, nil
	}
	accounts, err := n.realm.ListAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("read trading access accounts: %w", err)
	}
	connections, err := n.realm.ListTradingConnections(ctx)
	if err != nil {
		return nil, fmt.Errorf("read trading access connections: %w", err)
	}
	modes := make(map[domain.ExternalID]domain.TradingMode, len(connections))
	for _, connection := range connections {
		modes[connection.ExternalID] = connection.Mode
	}
	states := make(map[domain.AccountID]tradingAccessState)
	for _, row := range accounts {
		if account != "" && row.Code != account || group != "" && row.GroupCode != group {
			continue
		}
		access, err := n.realm.ListTradingAccess(ctx, row.Code)
		if err != nil {
			return nil, fmt.Errorf("read trading access for account %s: %w", row.Code, err)
		}
		var paper bool
		live := 0
		for _, grant := range access {
			mode, found := modes[grant.Connection]
			if !found {
				return nil, fmt.Errorf("trading connection %s for account %s: %w", grant.Connection, row.Code, domain.ErrNotFound)
			}
			switch mode {
			case domain.TradingModePaper:
				paper = true
			case domain.TradingModeLive:
				live++
			default:
				return nil, fmt.Errorf("trading connection mode %q for account %s", mode, row.Code)
			}
		}
		states[row.Code] = tradingAccessState{account: row, mixed: paper && live > 0, multipleLive: live >= 2}
	}
	return states, nil
}

func (n *localNode) publishTradingAccessTransitions(ctx context.Context, before map[domain.AccountID]tradingAccessState, account domain.AccountID, group string, caller domain.Caller) error {
	if n.tradingAccessObserver == nil && n.liveConnectionsObserver == nil {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	scope, err := requirePostCommitScope(ctx)
	if err != nil {
		return err
	}
	after, err := n.captureTradingAccessState(ctx, account, group)
	if err != nil {
		scope.callbacks = append(scope.callbacks, func() error {
			return &domain.TradingAccessNotificationError{Cause: fmt.Errorf("inspect committed trading access: %w", err)}
		})
		return nil
	}
	// Reentrant operations and retained channel contexts must own a new scope,
	// rather than append to this draining or already completed collector.
	observerCtx := detachPostCommit(ctx)
	queue := func(observer func(context.Context, domain.Account, domain.Caller) error, account domain.Account, warning string) {
		scope.callbacks = append(scope.callbacks, func() error {
			if err := observer(observerCtx, account, caller); err != nil {
				return &domain.TradingAccessNotificationError{Cause: fmt.Errorf("publish %s warning for account %s: %w", warning, account.Code, err)}
			}
			return nil
		})
	}
	for code, state := range after {
		previous := before[code]
		if n.tradingAccessObserver != nil && state.mixed && !previous.mixed {
			queue(n.tradingAccessObserver, state.account, "mixed trading access")
		}
		if n.liveConnectionsObserver != nil && state.multipleLive && !previous.multipleLive {
			queue(n.liveConnectionsObserver, state.account, "multiple live connections")
		}
	}
	return nil
}
