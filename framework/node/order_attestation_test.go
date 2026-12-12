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
	"reflect"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
)

type reportProjectionRealm struct {
	store.RealmStore
}

func (reportProjectionRealm) GetOrder(context.Context, domain.ExternalID) (domain.OrderDetail, error) {
	return domain.OrderDetail{}, errors.New("execution report read the full history")
}

type confirmationHistoryRealm struct{ store.RealmStore }

func (r confirmationHistoryRealm) GetOrder(ctx context.Context, id domain.ExternalID) (domain.OrderDetail, error) {
	detail, err := r.RealmStore.GetOrder(ctx, id)
	if err != nil {
		return domain.OrderDetail{}, err
	}
	detail.Order.PrincipalTitle = "Order author"
	for i := range detail.Events {
		detail.Events[i].PrincipalTitle = "Event author"
	}
	return detail, nil
}

func TestNodeOrderCommandAttestations(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"hold", "immediate", "confirm", "cancel", "report"} {
		for _, fail := range []bool{false, true} {
			label := "commit"
			if fail {
				label = "rollback"
			}
			t.Run(name+"/"+label, func(t *testing.T) {
				ctx := context.Background()
				cause := errors.New("signing unavailable")
				active := false
				factory := func(_ context.Context, _ Node, op OrderOperation) (OrderAttestor, error) {
					if op.RequestType == domain.AttestationRequestExecutionReport &&
						(op.Recorded != nil || op.ReportOrder == nil || op.ReportOrder.ExternalID != op.Order || op.Mode != domain.SubmitModeHold) {
						t.Errorf("report lacks the stored order or its original submit mode")
					}
					return func(order domain.Order, _ OrderDecision) store.EventAttestor {
						return func(_ context.Context, event domain.OrderEvent) (domain.EventAttestation, bool, error) {
							if order.ExternalID.IsZero() || event.Order != order.ExternalID || event.ExternalID.IsZero() {
								t.Errorf("order %s event %s belongs to %s", order.ExternalID, event.ExternalID, event.Order)
							}
							if active && fail {
								return domain.EventAttestation{}, false, cause
							}
							return domain.EventAttestation{RequestType: op.RequestType, Mode: op.Mode, SignedEnvelope: "proof/" + event.ExternalID.String()}, true, nil
						}
					}, nil
				}
				eng := newFakeEngine()
				st := newMemoryStore("journal.db")
				if err := st.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				var fatal error
				n := newTestNodeWithStore(t, st, eng, func(err error) { fatal = err }, WithOrderAttestor(factory))
				t.Cleanup(func() { _ = n.Close() })
				order := domain.Order{ExternalID: "test-order", Account: "acc-1", BaseAsset: "AAPL", QuoteAsset: "USD",
					Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100"}
				preexisting := name != "hold" && name != "immediate"
				var before domain.OrderDetail
				if preexisting {
					order = submitShortcutOrder(t, n, n.realm, eng)
					var err error
					before, err = n.realm.GetOrder(ctx, order.ExternalID)
					if err != nil {
						t.Fatal(err)
					}
				}
				active = true
				var received *domain.OrderEvent
				var err error
				switch name {
				case "hold":
					var v OrderOutcome
					v, err = n.SubmitOrder(ctx, NewMutationKey(), order, domain.MissingAccountCreate, testCaller, nil)
					received = v.AttestedEvent
				case "immediate":
					var v OrderOutcome
					v, _, err = n.SubmitImmediate(ctx, NewMutationKey(), order, domain.MissingAccountCreate, testCaller, nil)
					received = v.AttestedEvent
				case "confirm":
					for attempt := range 2 {
						if attempt == 1 {
							// Replay the signed confirmation from history alone.
							n.orderAttestor.Store(nil)
							n.realm = confirmationHistoryRealm{n.realm}
						}
						var v OrderOutcome
						v, err = n.ConfirmOrder(ctx, NewMutationKey(), order.ExternalID, testCaller)
						if err != nil {
							break
						}
						received = v.AttestedEvent
						if v.PrincipalTitle != "" || received == nil || received.PrincipalTitle != "" {
							t.Errorf("confirmation contains display names or lacks its event: %+v, %+v", v.Order, received)
						}
					}
				case "cancel":
					var v OrderOutcome
					v, _, err = n.CancelOrder(ctx, NewMutationKey(), order.ExternalID, "20", "cancel", testCaller)
					received = v.AttestedEvent
				case "report":
					var v ExecutionReportOutcome
					realm := n.realm
					n.realm = reportProjectionRealm{realm}
					authorized := false
					n.orderAuthorizer = func(_ context.Context, request domain.AttestationRequestType, mode string,
						_ domain.EngineAccountID, current domain.Order, _ domain.Caller) error {
						if mode != domain.SubmitModeHold || current.ExternalID != order.ExternalID || request != domain.AttestationRequestExecutionReport {
							return domain.ErrForbidden
						}
						authorized = true
						return nil
					}
					v, err = n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{Order: order.ExternalID, OrderStatus: domain.OrderStatusAccepted}, testCaller)
					n.realm = realm
					if !authorized {
						t.Fatal("report skipped order authorization")
					}
					received = v.AttestedEvent
				}
				if received != nil && received.PrincipalTitle != "" {
					t.Errorf("receipt contains a current display name: %q", received.PrincipalTitle)
				}
				after, readErr := n.realm.GetOrder(ctx, order.ExternalID)
				if fail {
					if !errors.Is(err, cause) || received != nil {
						t.Fatalf("error %v, event %+v, fatal %v", err, received, fatal)
					}
					if preexisting {
						if readErr != nil || !reflect.DeepEqual(before, after) {
							t.Fatalf("order changed on signing failure: before=%+v after=%+v error=%v", before, after, readErr)
						}
					} else if !errors.Is(readErr, domain.ErrNotFound) {
						t.Fatalf("rolled-back submit lookup = %v", readErr)
					}
					return
				}
				if err != nil || readErr != nil || received == nil || received.Attestation == nil {
					t.Fatalf("submit = %v, read = %v, event %+v", err, readErr, received)
				}
				for _, event := range after.Events {
					if event.ExternalID == received.ExternalID && reflect.DeepEqual(event.Attestation, received.Attestation) {
						return
					}
				}
				t.Fatalf("receipt %+v missing in journal %+v", received, after.Events)
			})
		}
	}
}
