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

package officer

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/alerts"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/internal/polltest"
)

// waitBlockAlerts waits until the open alerts are exactly the wanted blocks and
// returns them.
func waitBlockAlerts(t *testing.T, service *alerts.Service, ctx context.Context, want ...accountBlockedPayload) []alerts.Alert {
	t.Helper()
	wanted := map[accountBlockedPayload]bool{}
	for _, block := range want {
		wanted[block] = true
	}
	var open []alerts.Alert
	polltest.Until(func() bool {
		list, err := service.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		open = list.Alerts
		blocks := map[accountBlockedPayload]bool{}
		for _, alert := range open {
			var payload accountBlockedPayload
			if err := json.Unmarshal(alert.Payload, &payload); err != nil {
				t.Fatal(err)
			}
			blocks[payload] = true
		}
		return len(open) == len(want) && reflect.DeepEqual(blocks, wanted)
	})
	return open
}

func TestAccountBlockedAlertLossLimit(t *testing.T) {
	cp, service, ctx := orderReviewAlertApp(t)
	if _, err := cp.SetAccountCurrency(ctx, "other", "USD", domain.MissingAssetReject); err != nil {
		t.Fatal(err)
	}
	if _, err := cp.PutSpotFundsPnlBoundsLimit(ctx, domain.LimitSpotFundsPnlBounds{
		Mode: domain.RuleModeReject, Axis: domain.SpotFundsPnlAxisRealized, Scope: domain.ScopeAccount, Account: "other", Currency: "USD", LowerBound: "-100",
	}, domain.LimitWriteReplace, domain.MissingAccountReject); err != nil {
		t.Fatal(err)
	}
	fill := func(side domain.OrderSide, price string) {
		t.Helper()
		order := domain.Order{
			Account: "other", BaseAsset: "AAPL", QuoteAsset: "USD", Side: side,
			AmountKind: domain.OrderAmountKindQuantity, AmountValue: "2", Price: price,
		}
		approval, err := cp.SubmitOrder(ctx, order, domain.SubmitModeHold, domain.MissingAccountReject)
		if err != nil || approval.Verdict != domain.VerdictAccept {
			t.Fatalf("submit = %+v, %v", approval, err)
		}
		if _, _, err := cp.ApplyExecutionReport(ctx, domain.ExecutionReportInput{
			Order: domain.ExternalID(approval.OrderExternalID), OrderStatus: domain.OrderStatusFilled, Account: "other", BaseAsset: "AAPL", QuoteAsset: "USD", Side: side,
			FillQuantity: "2", FillPrice: price, LeavesQuantity: "0",
		}); err != nil {
			t.Fatal(err)
		}
	}
	fill(domain.OrderSideBuy, "100")
	fill(domain.OrderSideSell, "40")
	account, _, err := cp.GetAccountState(ctx, "other")
	if err != nil || !account.Blocked {
		t.Fatalf("account = %+v, %v; want a loss-limit block", account, err)
	}
	block, _ := accountBlock(account)
	alert := waitBlockAlerts(t, service, ctx, block)[0]
	if block.Code == "" || !strings.Contains(block.Details, "-120") || !strings.Contains(block.Details, "-100") {
		t.Fatalf("payload %+v names no code, loss and limit", block)
	}
	if alert.At.IsZero() || !reflect.DeepEqual(alert.Actions, []string{"close"}) {
		t.Fatalf("alert = %+v", alert)
	}
	if _, err := service.Resolve(ctx, alert.ID, "close", json.RawMessage(`{}`)); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("closing the alert of a blocked account = %v, want a conflict", err)
	}
	if _, err := cp.UnblockAccount(ctx, "other", domain.MissingAccountReject); err != nil {
		t.Fatal(err)
	}
	waitBlockAlerts(t, service, ctx)
	rows, err := cp.ListAudit(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	row := auditRowForAction(t, rows, domain.AuditActionResolveAlert)
	if row.Source != domain.SourceSystem || row.Actor != "" || row.Detail.Params["alert"] != alert.ID {
		t.Fatalf("closing audit = %+v", row)
	}
}

func TestAccountBlockedAlertFollowsAccount(t *testing.T) {
	cp, service, ctx := orderReviewAlertApp(t)
	block := func(ctx context.Context, account domain.AccountID, reason string) {
		t.Helper()
		if _, err := cp.BlockAccount(ctx, account, reason, domain.MissingAccountReject); err != nil {
			t.Fatal(err)
		}
	}
	block(auth.ContextWithCaller(ctx, domain.Caller{Source: domain.SourceMCP, Principal: domain.PrincipalOperator}), "other", "agent stop")
	first := waitBlockAlerts(t, service, ctx, accountBlockedPayload{Account: "other", Reason: "agent stop"})[0]
	if first.Source != domain.SourceMCP {
		t.Fatalf("source = %q, want the surface that blocked the account", first.Source)
	}
	block(ctx, "default", "")
	block(ctx, "other", "operator stop")
	for _, alert := range waitBlockAlerts(t, service, ctx,
		accountBlockedPayload{Account: "other", Reason: "operator stop"}, accountBlockedPayload{Account: "default"}) {
		if alert.ID == first.ID {
			t.Fatal("a new reason kept the old alert")
		}
	}
	if _, err := cp.UpdateAccount(ctx, "other", domain.Account{Code: "renamed"}); err != nil {
		t.Fatal(err)
	}
	waitBlockAlerts(t, service, ctx, accountBlockedPayload{Account: "renamed", Reason: "operator stop"}, accountBlockedPayload{Account: "default"})
	if _, err := cp.SetAccountStatus(ctx, "renamed", domain.AccountStatusArchived); err != nil {
		t.Fatal(err)
	}
	defaultAlert := waitBlockAlerts(t, service, ctx, accountBlockedPayload{Account: "default"})[0]
	// A restore can bring an older alert of the same block.
	second := defaultAlert.Event
	second.ID = "restored"
	if err := service.Publish(ctx, second); err != nil {
		t.Fatal(err)
	}
	if _, err := cp.SetAccountStatus(ctx, "renamed", domain.AccountStatusActive); err != nil {
		t.Fatal(err)
	}
	waitBlockAlerts(t, service, ctx, accountBlockedPayload{Account: "renamed", Reason: "operator stop"}, accountBlockedPayload{Account: "default"})
	if err := cp.DeleteAccount(ctx, "renamed", true); err != nil {
		t.Fatal(err)
	}
	waitBlockAlerts(t, service, ctx, accountBlockedPayload{Account: "default"})
	if _, err := cp.CreateAccount(ctx, domain.Account{Code: "born-blocked", Blocked: true, BlockReason: "review first"}, domain.MissingAssetReject); err != nil {
		t.Fatal(err)
	}
	waitBlockAlerts(t, service, ctx, accountBlockedPayload{Account: "default"}, accountBlockedPayload{Account: "born-blocked", Reason: "review first"})
}
