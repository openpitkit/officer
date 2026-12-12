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

package alerts_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/alerts"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/alertdelivery"
)

type cancellationStore struct {
	alerts.Store
	cancel            context.CancelFunc
	cancelBeforeWrite bool
	event             *alerts.Event
	published         string
	deliveries        []alerts.Delivery
	audit             []store.AuditEntry
	caller            domain.Caller
}

func (s *cancellationStore) CreateAlert(ctx context.Context, event alerts.Event) error {
	if s.cancelBeforeWrite {
		s.cancel()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.event = &event
	s.cancel()
	return nil
}

func (s *cancellationStore) PublishAlert(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	s.caller = caller
	s.published = id
	return nil
}

func (s *cancellationStore) RecordAlertDelivery(ctx context.Context, _ string, delivery alerts.Delivery, entry store.AuditEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.deliveries = append(s.deliveries, delivery)
	s.audit = append(s.audit, entry)
	return nil
}

func TestPublishRequestCancellation(t *testing.T) {
	for _, name := range []string{"after commit", "before commit", "waiting for store"} {
		beforeCommit := name != "after commit"
		t.Run(name, func(t *testing.T) {
			caller := domain.Caller{Source: domain.SourceAPI, Principal: domain.PrincipalOperator}
			ctx, cancel := context.WithCancel(auth.ContextWithCaller(context.Background(), caller))
			defer cancel()
			st := &cancellationStore{cancel: cancel, cancelBeforeWrite: name == "waiting for store"}
			hostCalls := 0
			var hostErr error
			var hostCaller domain.Caller
			host := alerts.Channel{Name: "host", Deliver: func(channelCtx context.Context, _ alerts.Event) error {
				hostCalls++
				hostErr = channelCtx.Err()
				var err error
				hostCaller, err = auth.CallerFromContext(channelCtx)
				if err != nil {
					t.Fatal(err)
				}
				return hostErr
			}}
			validate := func(json.RawMessage) error { return nil }
			service, err := alerts.New(st, []alerts.Type{{Name: "notice", Validate: validate,
				Actions: map[string]alerts.Action{"close": {Validate: validate,
					Resolve: func(context.Context, alerts.Event, json.RawMessage) (json.RawMessage, error) {
						t.Fatal("Publish called a resolution handler")
						return nil, nil
					},
				}},
			}}, []alerts.Channel{host})
			if err != nil {
				t.Fatal(err)
			}
			id, err := domain.NewExternalID()
			if err != nil {
				t.Fatal(err)
			}
			event := alerts.Event{ID: id.String(), Type: "notice", At: time.Now().UTC(), Source: caller.Source, Payload: json.RawMessage(`{}`)}
			if name == "before commit" {
				cancel()
			}
			err = service.Publish(ctx, event)
			if beforeCommit {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Publish = %v, want cancellation", err)
				}
				if st.event != nil || st.published != "" || len(st.deliveries) != 0 || len(st.audit) != 0 || hostCalls != 0 {
					t.Fatal("cancelled request wrote alert, publication, receipt or audit")
				}
				return
			}
			var failure *alertdelivery.Error
			if !errors.As(err, &failure) || failure.ID != event.ID {
				t.Errorf("Publish = %v, want host delivery failure", err)
			}
			if hostCalls != 1 || !errors.Is(hostErr, context.Canceled) || hostCaller != caller {
				t.Errorf("host calls=%d err=%v caller=%+v", hostCalls, hostErr, hostCaller)
			}
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatal("CreateAlert did not cancel request after commit")
			}
			if st.event == nil || !reflect.DeepEqual(*st.event, event) {
				t.Fatal("stored event changed or missing")
			}
			if st.published != event.ID {
				t.Errorf("panel publication = %q, want %q", st.published, event.ID)
			}
			if !reflect.DeepEqual(st.deliveries, []alerts.Delivery{{Channel: "panel"}, {Channel: "host", Failed: true}}) {
				t.Errorf("delivery receipts = %+v", st.deliveries)
			}
			if len(st.audit) != 2 {
				t.Fatalf("delivery audit rows = %d, want 2", len(st.audit))
			}
			for i, channel := range []string{"panel", "host"} {
				entry := st.audit[i]
				code := domain.AuditDetailAlertDelivery
				if channel == "host" {
					code = domain.AuditDetailAlertDeliveryFailed
				}
				if entry.Action != domain.AuditActionAlertDelivery || entry.Actor != caller.Principal || entry.Source != caller.Source || entry.Detail.Code != code || entry.Detail.Params["alert"] != event.ID || entry.Detail.Params["channel"] != channel {
					t.Errorf("delivery audit = %+v", entry)
				}
			}
			if st.caller != caller {
				t.Errorf("channel context caller = %+v, want %+v", st.caller, caller)
			}
		})
	}
}
