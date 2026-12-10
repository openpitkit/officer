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

package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// MaxActiveExecutions includes the completion write, not just the callback.
const MaxActiveExecutions = 100

// Scheduler serializes claims. Independent jobs execute concurrently while
// the durable Running state keeps the next occurrence of the same job out.
type Scheduler struct {
	store   Store
	factory Factory

	lifecycle   sync.Mutex
	done        chan struct{}
	tickMu      sync.Mutex
	admission   context.Context
	cancel      context.CancelFunc
	slots       chan struct{}
	active      sync.WaitGroup
	lastWarning time.Time

	errMu  sync.Mutex
	runErr error
}

// Error reports a worker failure while a host is still serving. Stop also
// returns this error. Hosts must surface it or fail-stop; ready jobs alone do
// not prove that a worker is running.
func (s *Scheduler) Error() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.runErr
}

// New constructs a scheduler without starting it or recovering uncertain work.
// Start performs recovery. A host driving Tick itself must call Store.Recover
// once, after the old worker has stopped, before admitting ticks.
func New(store Store, factory Factory) (*Scheduler, error) {
	if store == nil || factory == nil {
		return nil, fmt.Errorf("scheduler requires store and task factory")
	}
	admission, cancel := context.WithCancel(context.Background())
	return &Scheduler{store: store, factory: factory, admission: admission, cancel: cancel,
		slots: make(chan struct{}, MaxActiveExecutions)}, nil
}

func (s *Scheduler) validateSpec(spec JobSpec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	task, err := s.factory(spec.Kind, spec.Config)
	if err != nil {
		return err
	}
	if task == nil {
		return fmt.Errorf("task factory returned no implementation")
	}
	return nil
}

// Add validates a definition and atomically persists it as Ready or Paused,
// as explicitly requested. A finished definition is stored as Completed.
// Three independently added definitions have three independent random IDs.
func (s *Scheduler) Add(ctx context.Context, spec JobSpec, initialState string) (Job, error) {
	if initialState != Ready && initialState != Paused {
		return Job{}, fmt.Errorf("initial job state must be ready or paused: %w", ErrInvalid)
	}
	if err := s.validateSpec(spec); err != nil {
		return Job{}, err
	}
	next, more, err := First(spec)
	if err != nil {
		return Job{}, err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Job{}, fmt.Errorf("generate scheduled job ID: %w", err)
	}
	job := Job{ID: hex.EncodeToString(random[:]), Spec: spec, State: initialState, Next: next, Revision: 1}
	if !more {
		job.State, job.Next = Completed, Occurrence{}
	}
	if err := s.store.Create(ctx, job); err != nil {
		return Job{}, err
	}
	return job, nil
}

// Get returns a definition with its durable status.
func (s *Scheduler) Get(ctx context.Context, id string) (Job, error) {
	return s.store.Get(ctx, id)
}

// List returns definitions, never a list of expanded future occurrences.
func (s *Scheduler) List(ctx context.Context) ([]Job, error) { return s.store.List(ctx) }

// History returns recorded past attempts, including partial failures.
func (s *Scheduler) History(ctx context.Context, id string) ([]Execution, error) {
	return s.store.History(ctx, id)
}

func (s *Scheduler) editable(ctx context.Context, id string, revision int64) (Job, error) {
	job, err := s.store.Get(ctx, id)
	if err != nil {
		return Job{}, err
	}
	if job.Revision != revision || job.State == Running {
		return Job{}, ErrConflict
	}
	return job, nil
}

// Update edits an inactive definition and leaves it paused for explicit
// activation. Successful count and past outcomes are retained. Recurrences
// start on their next future boundary, without erasing their original anchor.
func (s *Scheduler) Update(ctx context.Context, id string, revision int64, spec JobSpec, now time.Time) error {
	if err := s.validateSpec(spec); err != nil {
		return err
	}
	job, err := s.editable(ctx, id, revision)
	if err != nil {
		return err
	}
	next, more, err := First(spec)
	if err == nil && more && spec.Schedule.Kind != Once && !next.At.After(now) {
		next, more, err = Next(spec, next, now, job.CompletedRuns)
	}
	if err != nil {
		return err
	}
	more = more && withinEnd(spec, next, job.CompletedRuns)
	job.Spec, job.Next, job.State, job.Error = spec, next, Paused, ""
	if !more {
		job.State, job.Next = Completed, Occurrence{}
	}
	return s.store.Replace(ctx, job)
}

// Pause prevents future claims. It refuses an in-flight claim rather than
// cancelling a callback whose effects might already have committed.
func (s *Scheduler) Pause(ctx context.Context, id string, revision int64) error {
	job, err := s.editable(ctx, id, revision)
	if err != nil {
		return err
	}
	if job.State != Ready && job.State != Paused {
		return ErrConflict
	}
	job.State = Paused
	return s.store.Replace(ctx, job)
}

// Resume actions. Retry explicitly accepts potentially repeated external
// effects and retains the occurrence's idempotence key. Skip advances without
// counting success. Continue is only for an ordinary paused definition.
const (
	Continue = "continue"
	Retry    = "retry"
	Skip     = "skip"
)

// Resume requires an explicit decision for failed or interrupted work. It
// never silently replays an uncertain callback after process recovery.
func (s *Scheduler) Resume(ctx context.Context, id string, revision int64, action string, now time.Time) error {
	job, err := s.editable(ctx, id, revision)
	if err != nil {
		return err
	}
	switch {
	case job.State == Paused && action == Continue:
		job.State = Ready
	case (job.State == Failed || job.State == Interrupted) && action == Retry:
		job.State, job.Error = Ready, ""
	case (job.State == Failed || job.State == Interrupted) && action == Skip:
		if err := advance(&job, now); err != nil {
			return err
		}
		job.Error = ""
	default:
		return fmt.Errorf("resume action does not match job state: %w", ErrInvalid)
	}
	return s.store.Replace(ctx, job)
}

// Remove deletes an inactive definition; its execution history remains.
func (s *Scheduler) Remove(ctx context.Context, id string, revision int64) error {
	return s.store.Remove(ctx, id, revision)
}

func advance(job *Job, now time.Time) error {
	next, more, err := Next(job.Spec, job.Next, now, job.CompletedRuns)
	if err != nil {
		return err
	}
	job.State, job.Next = Ready, next
	if !more {
		job.State, job.Next = Completed, Occurrence{}
	}
	return nil
}

// Tick claims and records at most one due occurrence. A task error is returned
// in Execution and persisted as Failed, with no automatic retry. The error
// return reports a scheduler/store failure; a post-effect store error leaves
// the claim Running for explicit interruption recovery. now is the host's tick
// instant, allowing event-loop hosts to drive scheduling without another timer.
func (s *Scheduler) Tick(ctx context.Context, now time.Time) (Execution, bool, error) {
	job, now, claimed, err := s.claim(ctx, now, false)
	if err != nil || !claimed {
		return Execution{}, false, err
	}
	defer s.release()
	result, err := s.execute(context.WithoutCancel(ctx), job, now)
	return result, true, err
}

// Only the selector waits for a slot. No goroutine or claim is created for
// work that cannot start yet. Stop cancels a blocked selector or store read.
func (s *Scheduler) claim(ctx context.Context, now time.Time, live bool) (Job, time.Time, bool, error) {
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	select {
	case s.slots <- struct{}{}:
	default:
		if time.Since(s.lastWarning) >= time.Minute {
			s.lastWarning = time.Now()
			slog.Warn("scheduler waiting for a free execution slot", "limit", MaxActiveExecutions)
		}
		select {
		case <-ctx.Done():
			return Job{}, now, false, ctx.Err()
		case <-s.admission.Done():
			return Job{}, now, false, s.admission.Err()
		case s.slots <- struct{}{}:
		}
	}
	// A slot and cancellation may have become ready together.
	if err := s.admission.Err(); err != nil {
		<-s.slots
		return Job{}, now, false, err
	}
	claimCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.admission, cancel)
	defer stop()
	if err := claimCtx.Err(); err != nil {
		<-s.slots
		return Job{}, now, false, err
	}
	if actual := time.Now().UTC(); live && actual.After(now) {
		now = actual
	}
	job, claimed, err := s.store.Claim(claimCtx, now)
	if err != nil || !claimed {
		<-s.slots
		return Job{}, now, false, err
	}
	// A committed claim is accepted even if shutdown raced its return.
	s.active.Add(1)
	return job, now, true, nil
}

func (s *Scheduler) release() {
	<-s.slots
	s.active.Done()
}

func (s *Scheduler) execute(ctx context.Context, job Job, now time.Time) (Execution, error) {
	execution := Execution{Run: *job.Active, Outcome: Succeeded}
	var taskErr error
	var advanceErr error
	expired := job.Spec.Termination.Mode == Until && now.After(job.Spec.Termination.Until)
	if expired {
		execution.Outcome, execution.Reason = Skipped, "termination_elapsed"
	} else if job.Next.Skip {
		execution.Outcome, execution.Reason = Skipped, "missing_local_minute"
	} else {
		var task Task
		task, taskErr = s.factory(job.Spec.Kind, job.Spec.Config)
		if taskErr == nil {
			if task == nil {
				taskErr = fmt.Errorf("task factory returned no implementation")
			} else if job.Spec.Termination.Mode == Until && time.Now().After(job.Spec.Termination.Until) {
				execution.Outcome, execution.Reason = Skipped, "termination_elapsed"
			} else {
				execution.Result, taskErr = task.Run(ctx, execution.Run)
			}
		}
		if len(execution.Result) > 0 && !json.Valid(execution.Result) {
			taskErr = errors.Join(taskErr, fmt.Errorf("task returned invalid JSON result"))
			execution.Result = nil
		}
	}
	finished := time.Now().UTC()
	if now.After(finished) {
		finished = now.UTC()
	}
	execution.FinishedAt = finished
	job.Active = nil
	var skipped SkippedOccurrence
	if errors.As(taskErr, &skipped) && skipped.Reason != "" {
		execution.Outcome, execution.Reason, taskErr = Skipped, skipped.Reason, nil
	}
	if taskErr != nil {
		execution.Outcome, execution.Error = Failed, taskErr.Error()
		job.State, job.Error = Failed, taskErr.Error()
	} else {
		if execution.Outcome == Succeeded {
			job.CompletedRuns++
		}
		if err := advance(&job, finished); err != nil {
			job.State, job.Error = Failed, "calculate next occurrence: "+err.Error()
			advanceErr = fmt.Errorf("calculate next occurrence: %w", err)
		}
	}
	job.Last = &execution
	// Once a callback has run, cancellation must not discard its durable
	// outcome. A failed write remains an uncertain claim, never a success.
	if err := s.store.Finish(context.WithoutCancel(ctx), job, execution); err != nil {
		return execution, fmt.Errorf("persist execution completion: %w", err)
	}
	if advanceErr != nil {
		return execution, advanceErr
	}
	return execution, nil
}

// Start recovers interrupted claims after the previous owner has drained.
func (s *Scheduler) Start(ctx context.Context) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.done != nil {
		return ErrConflict
	}
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	if len(s.slots) != 0 {
		return ErrConflict
	}
	if err := s.store.Recover(ctx, time.Now().UTC()); err != nil {
		return err
	}
	s.cancel()
	s.admission, s.cancel = context.WithCancel(ctx)
	s.errMu.Lock()
	s.runErr = nil
	s.errMu.Unlock()
	s.done = make(chan struct{})
	go s.work(s.admission, s.done)
	return nil
}

func (s *Scheduler) fail(err error) {
	s.errMu.Lock()
	if s.runErr == nil {
		s.runErr = err
	}
	s.errMu.Unlock()
	s.cancel()
	slog.Error("scheduler stopped", "error", err)
}

func (s *Scheduler) work(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			for {
				job, start, claimed, err := s.claim(ctx, now, true)
				if err != nil {
					if ctx.Err() == nil || !errors.Is(err, ctx.Err()) {
						s.fail(err)
					}
					return
				}
				if !claimed {
					break
				}
				go s.run(context.WithoutCancel(ctx), job, start)
			}
		}
	}
}

func (s *Scheduler) run(ctx context.Context, job Job, start time.Time) {
	defer s.release()
	execution, err := s.execute(ctx, job, start)
	if err != nil {
		s.fail(err)
	}
	if execution.Error != "" {
		slog.Error("scheduled task failed", "job", execution.JobID, "run", execution.ID, "error", execution.Error)
	}
}

// Stop closes admission and joins every accepted execution, including the
// history write. Start opens a new admission period after recovery.
func (s *Scheduler) Stop() error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.cancel()
	// Detach the worker after the last in-flight claim registered its
	// execution. A later Tick observes cancellation before it can claim.
	s.tickMu.Lock()
	done := s.done
	s.done = nil
	s.tickMu.Unlock()
	if done != nil {
		<-done
	}
	s.active.Wait()
	if done == nil {
		return nil
	}
	return s.Error()
}
