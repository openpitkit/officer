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

package main

import (
	"context"
	"fmt"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"go.openpit.dev/officer"
	fwbackend "go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
)

const mcpCallRefusal = "`pit-officer mcp` only lists Officer's tools. To use them, start " +
	"`pit-officer serve`, open the panel and connect the agent as its MCP access page shows."

type mcpVersion string

func (v mcpVersion) Version() string { return string(v) }

// mcpListSource answers what the tool schemas depend on: whether clients
// choose accounts. Nothing else is behind it.
type mcpListSource struct{ frameworkmcp.Source }

func (mcpListSource) AccountFeatures() fwbackend.AccountFeatures {
	return fwbackend.EveryAccount{}.Features()
}

// runMCP lists the MCP tools over transport until the client disconnects and
// answers every tool call with mcpCallRefusal. It reads no configuration and
// opens no store, engine or listener.
func runMCP(args []string, transport sdkmcp.Transport) error {
	if len(args) != 0 {
		return fmt.Errorf("mcp takes no arguments, got %q; %s", args, mcpCallRefusal)
	}
	version, err := fwbackend.Version()
	if err != nil {
		return fmt.Errorf("resolve officer version: %w", err)
	}
	server, err := frameworkmcp.Build(
		officer.ListedTools(), mcpListSource{}, mcpVersion(version), httpx.AllowAll{}, domain.Caller{},
	)
	if err != nil {
		return err
	}
	server.AddReceivingMiddleware(refuseToolCalls)
	if err := server.Run(context.Background(), transport); err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	return nil
}

// refuseToolCalls answers a tool call before any tool runs: the tools have no
// Officer behind them.
func refuseToolCalls(next sdkmcp.MethodHandler) sdkmcp.MethodHandler {
	return func(ctx context.Context, method string, req sdkmcp.Request) (sdkmcp.Result, error) {
		if _, call := req.(*sdkmcp.CallToolRequest); call {
			return &sdkmcp.CallToolResult{
				IsError: true,
				Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: mcpCallRefusal}},
			}, nil
		}
		return next(ctx, method, req)
	}
}
