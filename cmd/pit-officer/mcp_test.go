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
	"io"
	"log/slog"
	"strings"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"go.openpit.dev/officer"
	"go.openpit.dev/officer/internal/config"
)

func TestMCPListsToolsAndRefusesCalls(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv(config.EnvMasterKey, "not-base64!")
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- runMCP(nil, serverTransport) }()

	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if info := session.InitializeResult().ServerInfo; info == nil || info.Name != "pit-officer" || info.Version != "dev" {
		t.Errorf("serverInfo = %+v, want pit-officer dev", info)
	}
	list, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if want := len(officer.ListedTools().Descriptors()); len(list.Tools) != want || want == 0 {
		t.Errorf("listed %d tools, want %d", len(list.Tools), want)
	}
	for _, tool := range list.Tools {
		result, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: tool.Name})
		if err != nil {
			t.Fatalf("call %s: %v", tool.Name, err)
		}
		text, ok := result.Content[0].(*sdkmcp.TextContent)
		if !result.IsError || !ok || text.Text != mcpCallRefusal {
			t.Errorf("call %s = %+v, want the refusal", tool.Name, result)
		}
	}
	if err := session.Close(); err != nil {
		t.Fatalf("close session: %v", err)
	}
	if err := <-done; err != nil {
		t.Errorf("runMCP after disconnect = %v, want nil", err)
	}
	assertEmptyDirectory(t, dir)
}

func TestMCPRefusesArguments(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := run([]string{"mcp", "-sqlite-path", "officer.db"}, logger, nil)
	if err == nil || !strings.Contains(err.Error(), "-sqlite-path") || !strings.Contains(err.Error(), mcpCallRefusal) {
		t.Fatalf("mcp with arguments = %v, want an error naming them and the way to connect", err)
	}
}
