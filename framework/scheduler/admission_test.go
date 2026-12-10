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

package scheduler_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"go.openpit.dev/officer/framework/scheduler"
)

type admissionStore struct {
	scheduler.Store
	claimed  int
	entered  chan string
	complete chan struct{}
	saved    chan scheduler.Execution
}

func (s *admissionStore) Recover(context.Context, time.Time) error { return nil }

func (s *admissionStore) Claim(_ context.Context, now time.Time) (scheduler.Job, bool, error) {
	s.claimed++
	id := fmt.Sprint(s.claimed)
	boundary := scheduler.Occurrence{At: now}
	return scheduler.Job{ID: id, State: scheduler.Running, Next: boundary,
		Spec:   scheduler.JobSpec{Kind: "work", Config: json.RawMessage("{}"), Schedule: scheduler.Schedule{Kind: scheduler.Once, StartAt: now}},
		Active: &scheduler.Run{JobID: id, ID: id, Attempt: 1, Occurrence: boundary, StartedAt: now}}, true, nil
}

func (s *admissionStore) Run(ctx context.Context, run scheduler.Run) (json.RawMessage, error) {
	s.entered <- run.ID
	if run.ID == "1" {
		return nil, errors.New("task failed")
	}
	return nil, ctx.Err()
}

func (s *admissionStore) Finish(ctx context.Context, _ scheduler.Job, execution scheduler.Execution) error {
	<-s.complete
	s.saved <- execution
	return ctx.Err()
}

func TestAdmissionWaitsForCompletionAndStopsAtCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const limit = 100
		store := &admissionStore{entered: make(chan string, limit+2), complete: make(chan struct{}), saved: make(chan scheduler.Execution, limit+2)}
		worker, err := scheduler.New(store, func(string, json.RawMessage) (scheduler.Task, error) { return store, nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := worker.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		<-store.entered
		synctest.Wait()
		if store.claimed != limit || len(store.entered) != limit-1 {
			t.Errorf("claims=%d pending=%d", store.claimed, len(store.entered))
		}
		store.complete <- struct{}{}
		synctest.Wait()
		if store.claimed != limit+1 || len(store.saved) != 1 {
			t.Errorf("claims after release=%d saved=%d", store.claimed, len(store.saved))
		}
		stopped := make(chan error, 1)
		go func() { stopped <- worker.Stop() }()
		synctest.Wait()
		if len(stopped) != 0 {
			t.Error("Stop returned with Finish still blocked")
		}
		close(store.complete)
		if err := <-stopped; err != nil {
			t.Fatal(err)
		}
		if store.claimed != limit+1 || len(store.saved) != limit+1 {
			t.Fatalf("shutdown claims=%d saved=%d", store.claimed, len(store.saved))
		}
		close(store.saved)
		failed := 0
		for execution := range store.saved {
			if execution.Outcome == scheduler.Failed {
				failed++
				if execution.ID != "1" || execution.Error != "task failed" {
					t.Errorf("unexpected failure %+v", execution)
				}
			}
		}
		if failed != 1 {
			t.Errorf("failed=%d", failed)
		}
		if _, ran, err := worker.Tick(t.Context(), time.Now()); ran || !errors.Is(err, context.Canceled) {
			t.Fatalf("tick after stop: %v %v", ran, err)
		}
	})
}
