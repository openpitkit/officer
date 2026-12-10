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
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
)

func (r *memoryRealm) AppendAudit(
	_ context.Context, entry store.AuditEntry,
) error {
	if err := validateMemoryAudit(entry); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.audit = append(r.audit, r.auditRow(entry))
	return nil
}

// validateMemoryAudit runs the checks the SQLite store runs on every audit
// write, so a node test cannot pass on a row the real store rejects.
func validateMemoryAudit(entry store.AuditEntry) error {
	if err := domain.ValidateAuditDecision(
		entry.Action, entry.OrderID, entry.Verdict, entry.RejectCode,
	); err != nil {
		return err
	}
	return entry.Detail.Validate()
}

func (r *memoryRealm) AppendAuditBatch(
	_ context.Context, entries []store.AuditEntry,
) error {
	for _, entry := range entries {
		if err := validateMemoryAudit(entry); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, entry := range entries {
		r.audit = append(r.audit, r.auditRow(entry))
	}
	return nil
}

type auditCallTrackingRealm struct {
	store.RealmStore
	appendCalls      int
	appendBatchCalls int
}

func (r *auditCallTrackingRealm) AppendAudit(
	context.Context, store.AuditEntry,
) error {
	r.appendCalls++
	return errors.New("AppendAudit reached")
}

func (r *auditCallTrackingRealm) AppendAuditBatch(
	context.Context, []store.AuditEntry,
) error {
	r.appendBatchCalls++
	return errors.New("AppendAuditBatch reached")
}

func TestLocalNodeValidatesAuditDecisionBeforeStore(t *testing.T) {
	t.Parallel()

	t.Run("single entry", func(t *testing.T) {
		realm := &auditCallTrackingRealm{
			RealmStore: newMemoryStore("audit-funnel-single.db").realm,
		}
		n := &localNode{realm: realm}
		err := n.audit(context.Background(), domain.Caller{}, store.AuditEntry{
			Action:  domain.AuditActionCreateAccount,
			Verdict: "accept",
		})
		const want = "store: audit action \"create_account\" has decision metadata: invalid"
		if err == nil || errors.Is(err, domain.ErrInvalid) || err.Error() != want {
			t.Fatalf("audit error = %v, want %q", err, want)
		}
		if realm.appendCalls != 0 {
			t.Fatalf("AppendAudit calls = %d, want 0", realm.appendCalls)
		}
	})

	t.Run("batch", func(t *testing.T) {
		realm := &auditCallTrackingRealm{
			RealmStore: newMemoryStore("audit-funnel-batch.db").realm,
		}
		n := &localNode{realm: realm}
		err := n.auditBatch(context.Background(), domain.Caller{}, []store.AuditEntry{
			{Action: domain.AuditActionCreateAccount},
			{
				Action:  domain.AuditActionCreateAccount,
				OrderID: "decision-on-unrelated-action",
			},
		})
		const want = "store: audit action \"create_account\" has decision metadata: invalid"
		if err == nil || errors.Is(err, domain.ErrInvalid) || err.Error() != want {
			t.Fatalf("auditBatch error = %v, want %q", err, want)
		}
		if realm.appendBatchCalls != 0 {
			t.Fatalf(
				"AppendAuditBatch calls = %d, want 0",
				realm.appendBatchCalls,
			)
		}
	})
}

func TestMemoryRealmValidatesAuditDecisionMetadata(t *testing.T) {
	t.Parallel()

	t.Run("single entry", func(t *testing.T) {
		realm := newMemoryStore("audit-single.db").realm
		err := realm.AppendAudit(context.Background(), store.AuditEntry{
			Action:  domain.AuditActionCreateAccount,
			Verdict: "accept",
		})
		if !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("AppendAudit error = %v, want ErrInvalid", err)
		}
		rows, listErr := realm.ListAudit(context.Background(), 10)
		if listErr != nil {
			t.Fatalf("ListAudit: %v", listErr)
		}
		if len(rows) != 0 {
			t.Fatalf("invalid audit entry persisted rows: %+v", rows)
		}
	})

	t.Run("atomic batch", func(t *testing.T) {
		realm := newMemoryStore("audit-batch.db").realm
		err := realm.AppendAuditBatch(context.Background(), []store.AuditEntry{
			{
				Action: domain.AuditActionCreateAccount,
				Detail: domain.NewAuditDetail(
					domain.AuditDetailCreateAccount, domain.AuditDetailParams{"account": "acc-1"},
				),
			},
			{
				Action:  domain.AuditActionCreateAccount,
				OrderID: "decision-on-unrelated-action",
				Detail: domain.NewAuditDetail(
					domain.AuditDetailCreateAccount, domain.AuditDetailParams{"account": "acc-2"},
				),
			},
		})
		if !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("AppendAuditBatch error = %v, want ErrInvalid", err)
		}
		rows, listErr := realm.ListAudit(context.Background(), 10)
		if listErr != nil {
			t.Fatalf("ListAudit: %v", listErr)
		}
		if len(rows) != 0 {
			t.Fatalf("invalid audit batch persisted partial rows: %+v", rows)
		}
	})
}

func (r *memoryRealm) auditRow(entry store.AuditEntry) domain.AuditRow {
	return domain.AuditRow{
		OrderID: entry.OrderID, Verdict: entry.Verdict, RejectCode: entry.RejectCode,
		At:           time.Now().UTC(),
		ExternalID:   r.nextExternalID(),
		Actor:        entry.Actor,
		ActorTitle:   entry.ActorTitle,
		Action:       entry.Action,
		Account:      entry.Account,
		AccountTitle: entry.AccountTitle,
		Asset:        entry.Asset,
		Group:        entry.Group,
		Detail:       entry.Detail,
		Source:       entry.Source,
	}
}

func (r *memoryRealm) ListAudit(_ context.Context, n int) ([]domain.AuditRow, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if n <= 0 {
		return []domain.AuditRow{}, nil
	}
	out := make([]domain.AuditRow, 0, min(n, len(r.audit)))
	for i := len(r.audit) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, r.audit[i])
	}
	return out, nil
}

func (r *memoryRealm) ListAuditFiltered(
	_ context.Context, filter domain.AuditFilter, n int,
) ([]domain.AuditRow, error) {
	if err := memoryRestrictionSupported(filter.Restriction); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if n <= 0 {
		return []domain.AuditRow{}, nil
	}
	var out []domain.AuditRow
	for i := len(r.audit) - 1; i >= 0 && len(out) < n; i-- {
		row := r.audit[i]
		if !restrictionMatches(filter.Restriction, row.Account) {
			continue
		}
		if filter.Account != "" && row.Account != filter.Account {
			continue
		}
		if filter.Source != "" && row.Source != filter.Source {
			continue
		}
		if len(filter.Actions) > 0 && !slices.Contains(filter.Actions, row.Action) {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

func (r *memoryRealm) ListAuditRows(
	ctx context.Context, filter store.AuditListFilter,
) (store.AuditListPage, error) {
	if err := memoryRestrictionSupported(filter.Restriction); err != nil {
		return store.AuditListPage{}, err
	}
	rows, err := r.ListAudit(ctx, math.MaxInt)
	if err != nil {
		return store.AuditListPage{}, err
	}
	out := make([]domain.AuditRow, 0, len(rows))
	for _, row := range rows {
		if !filter.ExternalID.IsZero() && row.ExternalID != filter.ExternalID {
			continue
		}
		if !restrictionMatches(filter.Restriction, row.Account) ||
			!textMatches(filter.Account, row.Account.String()) ||
			!textMatches(filter.Asset, row.Asset) ||
			!textMatches(filter.Group, row.Group) ||
			!textMatches(filter.Actor, row.Actor) {
			continue
		}
		if filter.Source != "" && row.Source != filter.Source {
			continue
		}
		if len(filter.Actions) > 0 && !slices.Contains(filter.Actions, row.Action) {
			continue
		}
		out = append(out, row)
	}
	total := len(out)
	if filter.Page.Limit > 0 {
		start := min(max(filter.Page.Offset, 0), len(out))
		end := min(start+filter.Page.Limit, len(out))
		out = out[start:end]
	}
	return store.AuditListPage{Rows: out, Total: total}, nil
}
