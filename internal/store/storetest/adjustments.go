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

// Package storetest shares store contracts and adjustment fixtures.
package storetest

import (
	"fmt"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/adjustoutcome"
)

// Adjustment builds an absolute correction with the supplied signed deltas.
func Adjustment(t *testing.T, account domain.AccountID, asset string, out domain.AdjustmentOutcomeAccepted) store.AccountAdjustmentPersistence {
	t.Helper()
	cmd, err := buildAdjustment(account, asset, out)
	if err != nil {
		t.Fatalf("adjustment fixture for %s: %v", asset, err)
	}
	return cmd
}

func buildAdjustment(account domain.AccountID, asset string, out domain.AdjustmentOutcomeAccepted) (store.AccountAdjustmentPersistence, error) {
	req := domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeCorrection, Asset: asset, AverageEntryPrice: out.AverageEntryPrice,
		RealizedPnl: out.RealizedPnlResult, RealizedPnlHaltReason: out.RealizedPnlHaltReason,
	}
	if out.BalanceResult != "" {
		req.Balance = &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: out.BalanceResult}
	}
	if out.HeldResult != "" {
		req.Held = &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: out.HeldResult}
	}
	if out.IncomingResult != "" {
		req.Incoming = &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: out.IncomingResult}
	}
	if len(out.ShortProceeds) > 0 {
		change := out.ShortProceeds[0]
		req.ShortProceeds = &domain.ShortProceedsAdjustment{Currency: change.Currency,
			Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: change.Absolute}, CostBasis: change.CostBasis}
	}
	return adjustmentPair(account, req, out)
}

// ValidateAdjustmentFixture checks the shape the SDK adapter guarantees
// before applying the production request and outcome consistency rules.
func ValidateAdjustmentFixture(req domain.AdjustmentRequest, got domain.AdjustmentOutcomeAccepted) error {
	switch {
	case !req.HasValue():
		return fmt.Errorf("accepted adjustment without a request value")
	case len(got.ShortProceeds) > 1:
		return fmt.Errorf("multiple proceeds outcomes for one request")
	case (got.BalanceResult != "") != (got.BalanceDelta != ""):
		return fmt.Errorf("balance result and delta must occur together")
	case (got.HeldResult != "") != (got.HeldDelta != ""):
		return fmt.Errorf("held result and delta must occur together")
	case (got.IncomingResult != "") != (got.IncomingDelta != ""):
		return fmt.Errorf("incoming result and delta must occur together")
	case (got.RealizedPnlResult != "") != (got.RealizedPnlDelta != ""):
		return fmt.Errorf("realized P&L result and delta must occur together")
	case len(got.ShortProceeds) != 0 && got.ShortProceeds[0].Currency == "":
		return fmt.Errorf("missing short proceeds currency")
	case len(got.ShortProceeds) != 0 && got.ShortProceeds[0].Delta == "":
		return fmt.Errorf("missing short proceeds delta")
	case len(got.ShortProceeds) != 0 && got.ShortProceeds[0].Absolute == "":
		return fmt.Errorf("missing short proceeds absolute amount")
	}
	return adjustoutcome.Validate(req, got)
}

func adjustmentPair(account domain.AccountID, req domain.AdjustmentRequest, out domain.AdjustmentOutcomeAccepted) (store.AccountAdjustmentPersistence, error) {
	if err := ValidateAdjustmentFixture(req, out); err != nil {
		return store.AccountAdjustmentPersistence{}, err
	}
	asset := req.Asset
	return store.AccountAdjustmentPersistence{
		Adjustment: domain.AccountAdjustmentRecord{Account: account, Asset: asset, Source: domain.SourcePanel,
			Request: req, Accepted: &out},
		Audit: adjustmentAudit(account, asset),
	}, nil
}

func adjustmentAudit(account domain.AccountID, asset string) store.AuditEntry {
	return store.AuditEntry{Action: domain.AuditActionAdjustment, Account: account, Asset: asset, Source: domain.SourcePanel,
		Detail: domain.NewAuditDetail(domain.AuditDetailAdjustmentAccepted, domain.AuditDetailParams{
			"account": account.String(), "asset": asset, "adjustmentType": string(domain.AdjustmentTypeCorrection),
		})}
}

// SyntheticProceedsAbsolute distinguishes replacement from addition.
// A zero delta deliberately disagrees with the change from 7 to 9.
func SyntheticProceedsAbsolute(account domain.AccountID) store.AccountAdjustmentPersistence {
	return store.AccountAdjustmentPersistence{
		Adjustment: domain.AccountAdjustmentRecord{
			Account: account, Asset: "AAPL", Source: domain.SourcePanel,
			Request: domain.AdjustmentRequest{
				Type: domain.AdjustmentTypeCorrection, Asset: "AAPL",
				ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "USD",
					Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "9"}},
			},
			Accepted: &domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{
				{Currency: "USD", Delta: "0", Absolute: "9"},
			}},
		},
		Audit: adjustmentAudit(account, "AAPL"),
	}
}

// SyntheticMultiCurrency adds extra entries for store failure tests.
// A real adjustment can request only one proceeds currency.
func SyntheticMultiCurrency(t *testing.T, account domain.AccountID, out domain.AdjustmentOutcomeAccepted) store.AccountAdjustmentPersistence {
	t.Helper()
	if len(out.ShortProceeds) < 2 {
		t.Fatal("synthetic adjustment requires multiple proceeds entries")
	}
	changes := out.ShortProceeds
	out.ShortProceeds = changes[:1]
	cmd := Adjustment(t, account, "AAPL", out)
	cmd.Adjustment.Accepted.ShortProceeds = changes
	return cmd
}

// CheckAdjustmentPnl checks that omitted P&L preserves the stored state.
func CheckAdjustmentPnl(t *testing.T, seed func(*testing.T) store.RealmStore) {
	t.Helper()
	tests := []struct {
		name       string
		previous   *domain.Balance
		outcome    domain.AdjustmentOutcomeAccepted
		wantPnl    string
		wantReason domain.PnlHaltReason
	}{
		{
			name:    "new balance keeps pnl unset",
			outcome: domain.AdjustmentOutcomeAccepted{BalanceDelta: "1", BalanceResult: "1"},
		},
		{
			name: "explicit zero is authoritative",
			outcome: domain.AdjustmentOutcomeAccepted{
				BalanceDelta: "1", BalanceResult: "1", RealizedPnlDelta: "0", RealizedPnlResult: "0",
			},
			wantPnl: "0",
		},
		{
			name: "omission preserves numeric pnl",
			previous: &domain.Balance{
				Available: "1", RealizedPnl: "7.5",
			},
			outcome: domain.AdjustmentOutcomeAccepted{BalanceDelta: "1", BalanceResult: "2"},
			wantPnl: "7.5",
		},
		{
			name: "omission preserves pnl halt",
			previous: &domain.Balance{
				Available:             "1",
				RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx,
			},
			outcome:    domain.AdjustmentOutcomeAccepted{BalanceDelta: "1", BalanceResult: "2"},
			wantReason: domain.PnlHaltReasonMissingFx,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			st := seed(t)
			ctx := t.Context()
			if test.previous != nil {
				previous := *test.previous
				previous.Account = "acc-1"
				previous.Asset = "AAPL"
				if err := st.UpsertBalance(ctx, previous); err != nil {
					t.Fatalf("UpsertBalance: %v", err)
				}
			}

			if _, err := st.RecordAccountAdjustment(ctx, ProceedsCommand(t, "acc-1", test.outcome)); err != nil {
				t.Fatal(err)
			}
			history, err := st.ListAdjustments(ctx, "acc-1", "", 10)
			if err != nil || len(history) != 1 {
				t.Fatalf("adjustment history: %d rows, err=%v", len(history), err)
			}
			wantBalance := "1"
			if test.previous != nil {
				wantBalance = "2"
			}
			record := history[0]
			if record.Source != domain.SourcePanel || record.Request.Balance == nil || record.Request.Balance.Value != wantBalance {
				t.Fatalf("stored source=%q balance=%v, want panel and %s", record.Source, record.Request.Balance, wantBalance)
			}
			rows, err := st.ListAudit(ctx, 1)
			if err != nil || len(rows) != 1 || rows[0].Action != domain.AuditActionAdjustment ||
				rows[0].Detail.Text != "Adjustment for account acc-1, asset AAPL, type correction: accepted" {
				t.Fatalf("adjustment audit=%+v err=%v", rows, err)
			}
			balance := CheckProceeds(t, st, "acc-1", nil)
			if balance.Available != wantBalance {
				t.Fatalf("available = %q, want %s", balance.Available, wantBalance)
			}
			if balance.RealizedPnl != test.wantPnl ||
				balance.RealizedPnlHaltReason != test.wantReason {
				t.Fatalf(
					"realized pnl state = %q/%q, want %q/%q",
					balance.RealizedPnl,
					balance.RealizedPnlHaltReason,
					test.wantPnl,
					test.wantReason,
				)
			}
		})
	}
	t.Run("flat halted balance", func(t *testing.T) {
		st := seed(t)
		ctx := t.Context()
		if err := st.UpsertBalance(ctx, domain.Balance{
			Account: "acc-1", Asset: "AAPL", Available: "1",
			RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx,
		}); err != nil {
			t.Fatal(err)
		}
		cmd := ProceedsCommand(t, "acc-1", domain.AdjustmentOutcomeAccepted{BalanceDelta: "-1", BalanceResult: "0"})
		if _, err := st.RecordAccountAdjustment(ctx, cmd); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := st.GetBalance(ctx, "acc-1", "AAPL"); err != nil || ok {
			t.Fatalf("flat halted balance: ok=%v err=%v, want absent", ok, err)
		}
	})
}
