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

package relational

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	_ "modernc.org/sqlite"
)

func TestSQLLimitTableRejectsInvalidKeyShape(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		shape LimitKeyShape
	}{
		{"zero", limitKeyShapeInvalid},
		{"unknown", LimitKeyShape(255)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			table := limitTable{name: "limit_rate", noun: "rate limit", keyShape: tc.shape}
			t.Run("where", func(t *testing.T) {
				t.Parallel()
				_, err := table.pnlAxisKeyed()
				if err == nil || errors.Is(err, domain.ErrInvalid) {
					t.Fatalf("pnlAxisKeyed error = %v, want internal error", err)
				}
				if !strings.Contains(err.Error(), table.name) {
					t.Fatalf("pnlAxisKeyed error = %v, want table", err)
				}
			})
			t.Run("prune", func(t *testing.T) {
				t.Parallel()
				query, err := table.pruneQuery()
				if err == nil || errors.Is(err, domain.ErrInvalid) {
					t.Fatalf("pruneQuery error = %v, want internal error", err)
				}
				if !strings.Contains(err.Error(), table.name) {
					t.Fatalf("pruneQuery error = %v, want table", err)
				}
				if query != "" {
					t.Fatalf("pruneQuery = %q, want empty query", query)
				}
			})
		})
	}
}

func TestSQLLimitTableRejectsGenericPnlPrune(t *testing.T) {
	t.Parallel()
	table := limitTable{name: "limit_spot_funds_pnl_bound", keyShape: limitKeyShapePnlAxis}
	query, err := table.pruneQuery()
	if err == nil || errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("pruneQuery error = %v, want internal error", err)
	}
	if !strings.Contains(err.Error(), table.name) {
		t.Fatalf("pruneQuery error = %v, want table", err)
	}
	if query != "" {
		t.Fatalf("pruneQuery = %q, want empty query", query)
	}
}

func TestRestoreExecutionReportEventMissingReportIsNotFound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(ctx, `CREATE TABLE execution_report (id INTEGER, order_id INTEGER, external_id BLOB)`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	summary := backup.NewSummary()
	rt := restoreTx{
		tx:      tx,
		mode:    backup.RestoreModeOverwrite,
		summary: &summary,
	}
	err = rt.restoreExecutionReportEvent(ctx, backup.ExecutionReportEventLink{
		Report: domain.ExternalID("missing-report"),
		Event:  domain.ExternalID("missing-event"),
	})
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("restoreExecutionReportEvent = %v, want ErrNotFound", err)
	}
}

func TestMissingWrittenBalance(t *testing.T) {
	rt := restoreTx{writtenBalances: map[[2]string]bool{{"desk", "AAPL"}: true}}
	_, err := rt.balancesToSeed(nil, nil)
	if err == nil || errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "desk") || !strings.Contains(err.Error(), "AAPL") {
		t.Fatalf("missing written balance: %v", err)
	}
}
