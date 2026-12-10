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
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	fw "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/openpit/accountadjustment"
	"go.openpit.dev/openpit/asyncengine"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pkg/optional"
	"go.openpit.dev/openpit/pretrade"
	"go.openpit.dev/openpit/reject"
)

type rawTrade struct {
	pre    []accountadjustment.Outcome
	lock   pretrade.Lock
	post   pretrade.PostTradeResult
	report model.ExecutionReport
	before string
	err    error
}

func captureReservation(r asyncengine.OperationResult) rawTrade {
	lock, err := r.Lock()
	rows, readErr := r.AccountAdjustments()
	return rawTrade{lock: pretrade.NewLockFromBytes(slices.Clone(lock.Bytes())), pre: slices.Clone(rows), err: errors.Join(err, readErr)}
}

func capturePost(p pretrade.PostTradeResult) pretrade.PostTradeResult {
	p.AccountAdjustments = slices.Clone(p.AccountAdjustments)
	p.AccountBlocks = slices.Clone(p.AccountBlocks)
	p.AccountPnls = slices.Clone(p.AccountPnls)
	return p
}

type rawCheck struct {
	pass    bool
	rejects []reject.Reject
	reviews []reject.Reject
	block   *reject.AccountBlock
	err     error
}

func captureCheck(r asyncengine.OrderCheckResult) rawCheck {
	b, err := r.AccountBlock()
	reviews, reviewErr := r.Reviews()
	return rawCheck{r.Passed(), slices.Clone(r.Rejects()), slices.Clone(reviews), b, errors.Join(err, reviewErr)}
}

type proceedsEngine struct {
	fw.Engine
	mu                                          sync.Mutex
	lane                                        *proceedsLane
	trades                                      map[domain.ExternalID]rawTrade
	expected                                    map[domain.ExternalID]string
	reports, immediate, checks, restored, seeds int
	batch                                       accountadjustment.BatchResult
	batches                                     int
	check                                       rawCheck
	blocks                                      []domain.AccountBlock
}

func observeProceeds(e fw.Engine) *proceedsEngine {
	return &proceedsEngine{Engine: e, trades: make(map[domain.ExternalID]rawTrade), expected: make(map[domain.ExternalID]string)}
}

func (e *proceedsEngine) SeedAccountBlocks() []domain.AccountBlock {
	blocks := e.Engine.(interface{ SeedAccountBlocks() []domain.AccountBlock }).SeedAccountBlocks()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seeds++
	e.blocks = slices.Clone(blocks)
	return blocks
}

func (e *proceedsEngine) RestoredAccountBlockCause(b domain.AccountBlock) (reject.AccountBlock, error) {
	e.mu.Lock()
	e.restored++
	e.mu.Unlock()
	return e.Engine.(interface {
		RestoredAccountBlockCause(domain.AccountBlock) (reject.AccountBlock, error)
	}).RestoredAccountBlockCause(b)
}

func (e *proceedsEngine) ConfigurePolicy(ctx context.Context, p string, l fw.LimitSet) (fw.PolicyConfigurationResult, error) {
	result, err := e.Engine.ConfigurePolicy(ctx, p, l)
	e.mu.Lock()
	e.blocks = slices.Clone(result.AccountBlocks)
	e.mu.Unlock()
	return result, err
}

func (e *proceedsEngine) expect(t *testing.T, id domain.ExternalID, before string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, pending := e.expected[id]; pending {
		t.Fatalf("%s previous report expectation still pending", id)
	}
	e.expected[id] = before
	delete(e.trades, id)
	t.Cleanup(func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if want, pending := e.expected[id]; pending {
			raw := e.trades[id]
			if raw.err != nil || raw.before != want || raw.before == "" {
				t.Errorf("%s captured ReservedAmountBefore = %q, want %s, error %v", id, raw.before, want, raw.err)
			}
			delete(e.expected, id)
		}
	})
}

func (e *proceedsEngine) trade(id domain.ExternalID) rawTrade {
	e.mu.Lock()
	defer e.mu.Unlock()
	raw := e.trades[id]
	if raw.err == nil && raw.before != "" && raw.before == e.expected[id] {
		delete(e.expected, id)
	}
	return raw
}

func (e *proceedsEngine) ReservedOrder(o domain.Order, r asyncengine.OperationResult) (fw.OrderResult, error) {
	raw := captureReservation(r)
	e.mu.Lock()
	e.trades[o.ExternalID] = raw
	e.mu.Unlock()
	return e.Engine.ReservedOrder(o, r)
}

func (e *proceedsEngine) recordReport(id domain.ExternalID, raw rawTrade, report model.ExecutionReport, immediate bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if immediate {
		e.immediate++
	} else {
		e.reports++
	}
	raw.report = model.NewExecutionReportFromValues(report.Values())
	fill, ok := report.Fill().Get()
	before, present := fill.ReservedAmountBefore().Get()
	if !ok || !present || !before.IsQuantity() {
		raw.err = errors.Join(raw.err, fmt.Errorf("%s missing quantity ReservedAmountBefore", id))
	} else {
		raw.before = before.MustQuantity().Decimal().String()
		if expected, registered := e.expected[id]; !registered || raw.before != expected {
			raw.err = errors.Join(raw.err, fmt.Errorf("%s ReservedAmountBefore %s want %s", id, raw.before, e.expected[id]))
		}
	}
	e.trades[id] = raw
}

func (e *proceedsEngine) OrderModel(o domain.Order, flags fw.ReviewFlags) (model.Order, error) {
	if e.lane != nil && o.ExternalID == e.lane.second {
		e.lane.admitted()
	}
	return e.Engine.OrderModel(o, flags)
}

func (e *proceedsEngine) PrepareImmediateReservation(o domain.Order, r asyncengine.OperationResult) (fw.ImmediatePreparation, error) {
	if e.lane != nil && o.ExternalID == e.lane.second {
		e.lane.event("prepare")
	}
	raw := captureReservation(r)
	prep, err := e.Engine.PrepareImmediateReservation(o, r)
	if err == nil {
		e.recordReport(o.ExternalID, raw, prep.ExecutionReport, true)
	}
	return prep, err
}

func (e *proceedsEngine) ExecutionReportModel(in domain.ExecutionReportInput, d domain.OrderDetail) (model.ExecutionReport, error) {
	m, err := e.Engine.ExecutionReportModel(in, d)
	if err == nil {
		e.recordReport(in.Order, rawTrade{}, m, false)
	}
	return m, err
}

func (e *proceedsEngine) recordPost(id domain.ExternalID, p pretrade.PostTradeResult) {
	e.mu.Lock()
	defer e.mu.Unlock()
	raw := e.trades[id]
	raw.post = capturePost(p)
	e.trades[id] = raw
}

func (e *proceedsEngine) SettleImmediate(o domain.Order, prep fw.ImmediatePreparation, p pretrade.PostTradeResult) (fw.ImmediateResult, error) {
	if e.lane != nil && o.ExternalID == e.lane.second {
		e.lane.event("settle")
	}
	e.recordPost(o.ExternalID, p)
	return e.Engine.SettleImmediate(o, prep, p)
}

func (e *proceedsEngine) SettledExecutionReport(in domain.ExecutionReportInput, id param.AccountID, p pretrade.PostTradeResult) (fw.ExecutionReportResult, error) {
	e.recordPost(in.Order, p)
	return e.Engine.SettledExecutionReport(in, id, p)
}

func (e *proceedsEngine) CheckedOrder(probe domain.OrderProbe, r asyncengine.OrderCheckResult) (domain.CheckResult, error) {
	e.mu.Lock()
	e.check = captureCheck(r)
	e.checks++
	e.mu.Unlock()
	return e.Engine.CheckedOrder(probe, r)
}

func (e *proceedsEngine) AppliedAccountAdjustmentBatch(id domain.AccountID, req []domain.AdjustmentRequest, b accountadjustment.BatchResult) ([]fw.AdjustmentResult, *domain.AdjustmentOutcomeRejected, error) {
	e.mu.Lock()
	e.batches++
	e.batch = b
	e.batch.Outcomes = slices.Clone(b.Outcomes)
	e.batch.AccountBlocks = slices.Clone(b.AccountBlocks)
	if v, ok := b.BatchError.Get(); ok {
		v.Rejects = slices.Clone(v.Rejects)
		e.batch.BatchError = optional.Some(v)
	}
	e.mu.Unlock()
	return e.Engine.AppliedAccountAdjustmentBatch(id, req, b)
}
