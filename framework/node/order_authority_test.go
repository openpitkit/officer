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
)

func TestNodeCommandsCarryNoAttestorCallbacks(t *testing.T) {
	contract := reflect.TypeFor[Node]()
	for i := range contract.NumMethod() {
		method := contract.Method(i)
		for j := range method.Type.NumIn() {
			if arg := method.Type.In(j); arg.Kind() == reflect.Func {
				t.Errorf("node.%s argument %d takes a process-local callback: %s", method.Name, j, arg)
			}
		}
	}
}

func TestSubmitChecksAuthorityForTheAssignedOrder(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{domain.SubmitModeHold, domain.SubmitModeImmediate} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			var account domain.Account
			var concrete domain.ExternalID
			authorize := func(_ context.Context, operation domain.AttestationRequestType, requestedMode string,
				id domain.EngineAccountID, order domain.Order, caller domain.Caller) error {
				if operation != domain.AttestationRequestSubmit || requestedMode != mode ||
					id != account.EngineAccountID || id == 0 || caller != testCaller || order.Account != account.Code {
					t.Errorf("unexpected authority inputs %s %s %d %+v %+v", operation, requestedMode, id, order, caller)
				}
				if !order.ExternalID.IsZero() {
					concrete = order.ExternalID
					return domain.ErrForbidden
				}
				return nil
			}
			n, st := newTestNode(t, newFakeEngine(), WithOrderAuthorizer(authorize))
			var err error
			account, err = n.CreateAccount(ctx, NewMutationKey(), testAccount("acc-1"), testCaller, domain.MissingAssetCreate)
			if err != nil {
				t.Fatal(err)
			}
			order := domain.Order{Account: account.Code, BaseAsset: "AAPL", QuoteAsset: "USD",
				Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100"}
			if mode == domain.SubmitModeHold {
				_, err = n.SubmitOrder(ctx, NewMutationKey(), order, domain.MissingAccountReject, testCaller, nil)
			} else {
				_, _, err = n.SubmitImmediate(ctx, NewMutationKey(), order, domain.MissingAccountReject, testCaller, nil)
			}
			if !errors.Is(err, domain.ErrForbidden) || concrete.IsZero() {
				t.Fatalf("submit error = %v, assigned id = %s", err, concrete)
			}
			if _, err := st.GetOrder(ctx, concrete); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("rolled-back order lookup = %v", err)
			}
		})
	}
}
