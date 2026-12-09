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
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.openpit.dev/officer/framework/alerts"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
)

const agentMessage = "agent_message"

// Check the wire bytes before JSON decoding can replace malformed UTF-8.
type agentString string

func (s *agentString) UnmarshalJSON(raw []byte) error {
	if !httpx.ValidJSONUnicode(raw) || string(raw) == "null" {
		return fmt.Errorf("expected a UTF-8 string: %w", domain.ErrInvalid)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*s = agentString(value)
	return nil
}

type agentMessagePayload struct {
	Title agentString `json:"title" jsonschema:"Single line of up to 120 Unicode characters"`
	Text  agentString `json:"text,omitempty" jsonschema:"Plain text of up to 2000 Unicode characters; line feeds are allowed"`
}

func (p agentMessagePayload) validate() error {
	if strings.TrimSpace(string(p.Title)) == "" {
		return fmt.Errorf("title is required: %w", domain.ErrInvalid)
	}
	if err := validateAgentText("title", string(p.Title), 120); err != nil {
		return err
	}
	return validateAgentText("text", string(p.Text), 2000)
}

func validateAgentText(field, value string, limit int) error {
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > limit {
		return fmt.Errorf("%s must be valid UTF-8 with at most %d characters: %w", field, limit, domain.ErrInvalid)
	}
	for _, r := range value {
		if field == "text" && r == '\n' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) ||
			(field == "title" && unicode.In(r, unicode.Zl, unicode.Zp)) {
			return fmt.Errorf("%s contains a prohibited character: %w", field, domain.ErrInvalid)
		}
	}
	return nil
}

func agentMessageType() alerts.Type {
	return alerts.Type{
		Name:    agentMessage,
		Actions: map[string]alerts.Action{"acknowledge": acknowledgeAction()},
		Validate: func(raw json.RawMessage) error {
			var payload agentMessagePayload
			if err := json.Unmarshal(raw, &payload); err != nil {
				return err
			}
			return payload.validate()
		},
	}
}

type notificationReceipt struct {
	ID string `json:"id"`
}

func registerNotifyOperator(reg *frameworkmcp.ToolRegistry, s *alerts.Service) {
	d := frameworkmcp.ToolDescriptor{
		Name:             "notify_operator",
		Title:            "Notify operator",
		Description:      "Send a plain-text alert labelled as written by an AI agent. At most 20 agent alerts can remain open. Acknowledgement has no trading effect.",
		AgentDescription: "Send a labelled AI agent message to the operator.",
		Mutating:         true,
		Implemented:      true,
		DefaultEnabled:   true,
	}
	registerStandaloneTool(reg, d, func(ctx context.Context, _ *sdkmcp.ServerSession, p agentMessagePayload) (string, notificationReceipt, error) {
		var out notificationReceipt
		if err := p.validate(); err != nil {
			return "", out, frameworkmcp.ToolError(err)
		}
		caller, err := auth.CallerFromContext(ctx)
		if err != nil {
			return "", out, frameworkmcp.ToolError(err)
		}
		id, err := domain.NewExternalID()
		if err != nil {
			return "", out, frameworkmcp.ToolError(err)
		}
		payload, err := json.Marshal(p)
		if err != nil {
			return "", out, frameworkmcp.ToolError(err)
		}
		e := alerts.Event{ID: id.String(), Type: agentMessage, At: time.Now().UTC(), Source: caller.Source, Payload: payload}
		if err := s.Publish(ctx, e); err != nil {
			return "", out, frameworkmcp.ToolError(err)
		}
		return "Operator notified", notificationReceipt{ID: e.ID}, nil
	})
}
