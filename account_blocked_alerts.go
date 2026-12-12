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
	"fmt"
	"time"

	"go.openpit.dev/officer/framework/alerts"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
)

const accountBlockedAlert = "account_blocked"

// accountBlockedPayload is an account's own block. An operator or agent gives
// only a reason; a policy also names itself, its code and the figures.
type accountBlockedPayload struct {
	Account domain.AccountID `json:"account"`
	Reason  string           `json:"reason"`
	Policy  string           `json:"policy,omitempty"`
	Code    string           `json:"code,omitempty"`
	Details string           `json:"details,omitempty"`
}

func accountBlock(account domain.Account) (accountBlockedPayload, bool) {
	return accountBlockedPayload{
		Account: account.Code, Reason: account.BlockReason,
		Policy: account.BlockPolicy, Code: account.BlockCode, Details: account.BlockDetails,
	}, account.Blocked && !account.Archived
}

type blockedAccounts interface {
	GetAccountState(context.Context, domain.AccountID) (domain.Account, node.AccountLimits, error)
	ListAccountRows(context.Context, store.AccountListFilter) (store.AccountListPage, error)
	ListAuditRows(context.Context, store.AuditListFilter) (store.AuditListPage, error)
}

func accountBlockedType(visible func(context.Context, domain.AccountID) (bool, error), accounts blockedAccounts) alerts.Type {
	return alerts.Type{
		Name:    accountBlockedAlert,
		Visible: accountAlertVisibility(visible, "blocked account"),
		Validate: func(raw json.RawMessage) error {
			var payload struct {
				Account *domain.AccountID `json:"account"`
				Reason  *string           `json:"reason"`
			}
			if err := json.Unmarshal(raw, &payload); err != nil {
				return fmt.Errorf("blocked account payload: %w", err)
			}
			if payload.Account == nil || payload.Reason == nil {
				return fmt.Errorf("blocked account requires account and reason")
			}
			return domain.Internal(domain.ValidateAccountID(*payload.Account))
		},
		Actions: map[string]alerts.Action{
			"close": {
				Validate: validateEmptyAlertInput,
				Resolve: func(ctx context.Context, event alerts.Event, _ json.RawMessage) (json.RawMessage, error) {
					var payload accountBlockedPayload
					if err := json.Unmarshal(event.Payload, &payload); err != nil {
						return nil, err
					}
					caller, err := auth.CallerFromContext(ctx)
					if err != nil {
						return nil, err
					}
					// The producer also closes the second alert of one block, which a
					// restore can leave.
					if caller.Source == domain.SourceSystem {
						return json.RawMessage(`{"closed":true}`), nil
					}
					account, _, err := accounts.GetAccountState(ctx, payload.Account)
					if err != nil && !errors.Is(err, domain.ErrNotFound) {
						return nil, err
					}
					if current, blocked := accountBlock(account); err == nil && blocked && current == payload {
						return nil, fmt.Errorf("account %q is still blocked: %w", payload.Account, domain.ErrConflict)
					}
					return json.RawMessage(`{"closed":true}`), nil
				},
			},
		},
	}
}

// accountBlockedAlertProducer keeps one open alert for the current block of
// every active account.
type accountBlockedAlertProducer struct {
	service  *alerts.Service
	accounts blockedAccounts
}

func (p accountBlockedAlertProducer) sync(ctx context.Context) error {
	ctx = auth.ContextWithCaller(ctx, auth.SystemCaller())
	page, err := p.accounts.ListAccountRows(ctx, store.AccountListFilter{Status: store.StatusFilterBlocked})
	if err != nil {
		return err
	}
	missing := make(map[accountBlockedPayload]bool, len(page.Rows))
	for _, row := range page.Rows {
		if block, blocked := accountBlock(row.Account); blocked {
			missing[block] = true
		}
	}
	open, err := p.service.Open(ctx, accountBlockedAlert)
	if err != nil {
		return err
	}
	var failures []error
	for _, event := range open {
		var block accountBlockedPayload
		if err := json.Unmarshal(event.Payload, &block); err != nil {
			failures = append(failures, err)
			continue
		}
		if missing[block] {
			delete(missing, block)
			continue
		}
		// An operator may have closed it meanwhile.
		if _, err := p.service.Complete(ctx, event.ID, "close", json.RawMessage(`{}`)); err != nil && !errors.Is(err, domain.ErrNotFound) {
			failures = append(failures, err)
		}
	}
	for block := range missing {
		failures = append(failures, p.publish(ctx, block))
	}
	return errors.Join(failures...)
}

func (p accountBlockedAlertProducer) publish(ctx context.Context, block accountBlockedPayload) error {
	id, err := domain.NewExternalID()
	if err != nil {
		return err
	}
	payload, err := json.Marshal(block)
	if err != nil {
		return err
	}
	event := alerts.Event{ID: id.String(), Type: accountBlockedAlert, Payload: payload}
	event.At, event.Source, err = p.blocked(ctx, block.Account)
	if err != nil {
		return err
	}
	return p.service.Publish(ctx, event)
}

// blocked returns when and through which surface the account was last blocked.
// A block with no record under the account's code, after a rename or a restore,
// counts from now.
func (p accountBlockedAlertProducer) blocked(ctx context.Context, account domain.AccountID) (time.Time, domain.Source, error) {
	page, err := p.accounts.ListAuditRows(ctx, store.AuditListFilter{
		Account: store.TextMatcher{Fragments: []string{account.String()}, AnchorStart: true, AnchorEnd: true},
		Actions: []domain.AuditAction{domain.AuditActionBlock},
	})
	if err != nil {
		return time.Time{}, "", err
	}
	for _, row := range page.Rows {
		if row.Account == account {
			return row.At, row.Source, nil
		}
	}
	return time.Now().UTC(), domain.SourceSystem, nil
}
