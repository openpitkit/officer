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
	"log/slog"
	"time"
)

// accountBlockRetryInterval separates attempts of a failing observer.
const accountBlockRetryInterval = 15 * time.Second

// AccountBlockObserverHost optionally tells one observer that the set of
// blocked accounts may have changed.
type AccountBlockObserverHost interface {
	// InstallAccountBlockObserver starts a worker that calls observe at once and
	// after every change of an account's block, code, archive state or
	// existence. observe reads the accounts itself: calls are serial, run outside
	// node locks, and changes made during a call lead to one more call. A failed
	// call is logged and repeated. Close cancels the context and waits for the
	// worker. Install before the node serves requests: they read the worker
	// without locking.
	InstallAccountBlockObserver(observe func(context.Context) error) error
}

type accountBlockWorker struct {
	changed chan struct{}
	cancel  context.CancelFunc
	done    chan struct{}
}

func (n *localNode) InstallAccountBlockObserver(observe func(context.Context) error) error {
	if observe == nil {
		return fmt.Errorf("missing account block observer")
	}
	if n.accountBlocks != nil {
		return fmt.Errorf("account block observer already installed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	worker := &accountBlockWorker{changed: make(chan struct{}, 1), cancel: cancel, done: make(chan struct{})}
	n.accountBlocks = worker
	go func() {
		defer close(worker.done)
		for {
			var retry <-chan time.Time
			if err := observe(ctx); err != nil && ctx.Err() == nil {
				slog.Error("report blocked accounts", "error", err)
				retry = time.After(accountBlockRetryInterval)
			}
			select {
			case <-ctx.Done():
				return
			case <-worker.changed:
			case <-retry:
			}
		}
	}()
	return nil
}

// accountBlocksChanged wakes the observer without waiting for it. Call it after
// the change is stored.
func (n *localNode) accountBlocksChanged() {
	if n.accountBlocks == nil {
		return
	}
	select {
	case n.accountBlocks.changed <- struct{}{}:
	default:
	}
}

func (n *localNode) stopAccountBlockObserver() {
	if n.accountBlocks == nil {
		return
	}
	n.accountBlocks.cancel()
	<-n.accountBlocks.done
}
