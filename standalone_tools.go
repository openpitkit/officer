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
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	"go.openpit.dev/officer/mcptools"
)

// ListedTools returns every MCP tool a standalone Officer registers, for
// publishing their names, descriptions and schemas. Nothing backs the tools, so
// a server built from them must not run a call.
func ListedTools() *frameworkmcp.ToolRegistry {
	reg := frameworkmcp.NewToolRegistry()
	mcptools.RegisterTools(reg, nil)
	mcptools.RegisterAccountPnlResetTools(reg, nil)
	mcptools.RegisterAlertTools(reg, nil)
	registerNotifyOperator(reg, nil)
	registerMarketDataQuotes(reg, nil)
	return reg
}

func registerStandaloneTool[Input, Output any](reg *frameworkmcp.ToolRegistry, d frameworkmcp.ToolDescriptor, body frameworkmcp.ToolBody[Input, Output]) {
	d.Register = func(server *sdkmcp.Server, deps frameworkmcp.RegisterDeps) {
		tool := &sdkmcp.Tool{Name: d.Name, Description: d.Description}
		frameworkmcp.AddTool[Input, Output](server, tool, frameworkmcp.Guard(d, deps, body))
	}
	reg.Register(d)
}
