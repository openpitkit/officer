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
	"strings"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/alerts"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
)

func TestAgentMessagePayload(t *testing.T) {
	valid := agentMessagePayload{Title: agentString(strings.Repeat("界", 120)), Text: agentString(strings.Repeat("界", 1999) + "\n")}
	raw, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	typ := agentMessageType()
	if err := typ.Validate(raw); err != nil {
		t.Fatal(err)
	}
	for _, value := range []agentMessagePayload{
		{}, {Title: "   "}, {Title: valid.Title + "界"}, {Title: "title", Text: valid.Text + "界"},
		{Title: "line\nbreak"}, {Title: "line\u2028break"}, {Title: "line\u2029break"}, {Title: "title", Text: "bad\t"}, {Title: "title", Text: "bad\r"},
	} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if typ.Validate(data) == nil {
			t.Errorf("accepted invalid payload: %q", data)
		}
	}
	for _, r := range []rune{'\x00', '\x7f', '\u0085', '\u061c', '\u200e', '\u200f', '\u202a', '\u202b', '\u202c', '\u202d', '\u202e', '\u2066', '\u2067', '\u2068', '\u2069'} {
		for _, input := range []agentMessagePayload{{Title: agentString("title" + string(r))}, {Title: "title", Text: agentString(string(r))}} {
			if input.validate() == nil {
				t.Errorf("accepted U+%04X", r)
			}
		}
	}
	if err := typ.Validate([]byte("{\"title\":\"bad\xff\"}")); err == nil {
		t.Fatal("accepted invalid UTF-8")
	}
}

type uncertainAgentStore struct {
	storedFailureAlert
	createErr error
}

func (s uncertainAgentStore) CreateAlert(context.Context, alerts.Event) error {
	return s.createErr
}

func TestAgentMessageUncertainCreate(t *testing.T) {
	e := alerts.Event{ID: "message", Type: agentMessage, At: time.Now().UTC(), Source: domain.SourceMCP, Payload: json.RawMessage(`{"title":"fixture"}`)}
	ctx := auth.ContextWithCaller(t.Context(), domain.Caller{Source: e.Source, Principal: domain.PrincipalOperator})
	unknown := errors.New("write outcome unavailable")
	for _, tc := range []struct {
		name      string
		createErr error
		visible   bool
		payload   json.RawMessage
		confirmed bool
	}{
		{"matching event", unknown, true, e.Payload, true},
		{"matching event after duplicate and failed rollback", errors.Join(domain.ErrAlreadyExists, unknown), true, e.Payload, true},
		{"different immutable payload", errors.Join(domain.ErrAlreadyExists, unknown), true, json.RawMessage(`{"title":"another"}`), false},
		{"hidden event after conflict and failed rollback", errors.Join(domain.ErrConflict, unknown), false, e.Payload, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stored := e
			stored.Payload = tc.payload
			typ := agentMessageType()
			typ.Visible = func(context.Context, alerts.Event) (bool, error) { return tc.visible, nil }
			svc, err := alerts.New(uncertainAgentStore{storedFailureAlert{event: stored}, tc.createErr}, []alerts.Type{typ}, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, out, err := publishAgentMessage(ctx, svc, e)
			if tc.confirmed {
				if err != nil || out != (notificationReceipt{ID: e.ID, Status: "delivery_unconfirmed"}) {
					t.Fatalf("receipt=%+v err=%v", out, err)
				}
			} else {
				var failure *frameworkmcp.PublicToolError
				if !errors.As(err, &failure) || failure.Body != (notificationReceipt{ID: e.ID, Status: "persistence_unknown"}) {
					t.Fatalf("unconfirmed outcome=%v", err)
				}
				if failure.Message != "internal: internal error. Could not confirm storage of notification message. Resending risks a duplicate." {
					t.Fatalf("unconfirmed message=%q", failure.Message)
				}
			}
		})
	}
}

func TestAgentMessageResolvedDuringDelivery(t *testing.T) {
	var service *alerts.Service
	channel := alerts.Channel{Name: "host", Deliver: func(ctx context.Context, e alerts.Event) error {
		if _, err := service.Resolve(ctx, e.ID, "acknowledge", json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
		return errors.New("channel failed after acknowledgement")
	}}
	_, _, _, _, service = mixedAlertApp(t, []alerts.Channel{channel})
	ctx := auth.ContextWithCaller(t.Context(), domain.Caller{Source: domain.SourceMCP, Principal: domain.PrincipalOperator})
	e := alerts.Event{ID: "resolved", Type: agentMessage, At: time.Now().UTC(), Source: domain.SourceMCP, Payload: json.RawMessage(`{"title":"fixture"}`)}
	_, receipt, err := publishAgentMessage(ctx, service, e)
	if err != nil || receipt != (notificationReceipt{ID: e.ID, Status: "delivery_unconfirmed"}) {
		t.Fatalf("receipt=%+v err=%v", receipt, err)
	}
	if _, err := service.Detail(ctx, e.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("resolved message visible: %v", err)
	}
}
