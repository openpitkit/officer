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

package httpapi

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/backup"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
	"go.openpit.dev/officer/framework/web/httpapi/dto"
)

const (
	unsupportedMediaTypeRef = "#/components/responses/UnsupportedMediaTypeError"
	unauthorizedResponse    = "        \"401\":\n          $ref: \"#/components/responses/UnauthorizedError\"\n"
	foreignHostResponse     = "        \"403\":\n          $ref: \"#/components/responses/ForeignHostError\"\n"
	mediaTypeResponse       = "        \"415\":\n          $ref: \"" + unsupportedMediaTypeRef + "\"\n"
	setupRequiredResponse   = "        \"503\":\n          $ref: \"#/components/responses/SetupRequiredError\"\n"
	// bearerSecurity is the global requirement of the API token.
	bearerSecurity = "\nsecurity:\n  - bearerAuth: []\n"
	// bearerScheme opens the security scheme of the API token.
	bearerScheme = "\n  securitySchemes:\n    bearerAuth:\n      type: http\n      scheme: bearer\n"
)

func TestOpenAPIBackupDataContract(t *testing.T) {
	spec := string(openapiSpec)
	wantRequired, wantProperties := jsonMembers(reflect.TypeOf(backup.Data{}))
	gotRequired, gotProperties := openAPISchemaMembers(t, spec, "BackupData")
	if !reflect.DeepEqual(gotRequired, wantRequired) || !reflect.DeepEqual(gotProperties, wantProperties) {
		t.Fatalf("OpenAPI BackupData = required %v properties %v, want required %v properties %v as backup.Data encodes",
			gotRequired, gotProperties, wantRequired, wantProperties)
	}
}

func TestOpenAPIBalanceContract(t *testing.T) {
	spec := string(openapiSpec)
	for name, value := range map[string]any{"Balance": httpx.BalanceDTO{}, "ShortProceeds": dto.ShortProceedsDTO{}} {
		wantRequired, wantProperties := jsonMembers(reflect.TypeOf(value))
		required, properties := openAPISchemaMembers(t, spec, name)
		if !reflect.DeepEqual(required, wantRequired) || !reflect.DeepEqual(properties, wantProperties) {
			t.Fatalf("%s required=%v properties=%v want %v %v", name, required, properties, wantRequired, wantProperties)
		}
	}
	schemas, ok := openAPIComponents(strings.Split(spec, "\n"), "schemas")
	if !ok {
		t.Fatal("missing OpenAPI schemas")
	}
	balance := openAPIFields(t, "Balance", schemas["Balance"])
	fields := openAPIFields(t, "Balance.properties", balance["properties"])
	archived := openAPIFields(t, "accountArchived", fields["accountArchived"])
	if strings.TrimSpace(archived["type"]) != "type: boolean" {
		t.Fatal("accountArchived must be a boolean")
	}
	bucket := openAPIFields(t, "shortProceeds", fields["shortProceeds"])
	element := openAPIFields(t, "ShortProceeds", schemas["ShortProceeds"])
	members := openAPIFields(t, "ShortProceeds.properties", element["properties"])
	if strings.TrimSpace(bucket["type"]) != "type: array" ||
		!strings.Contains(bucket["items"], `$ref: "#/components/schemas/ShortProceeds"`) ||
		!strings.Contains(members["currency"], "type: string") || !strings.Contains(members["amount"], "type: string") {
		t.Fatal("expected an array of ShortProceeds with string currency and amount")
	}
}

func TestOpenAPIAdjustmentProceeds(t *testing.T) {
	schemas, ok := openAPIComponents(strings.Split(string(openapiSpec), "\n"), "schemas")
	if !ok {
		t.Fatal("missing OpenAPI schemas")
	}
	properties := func(name string) map[string]string {
		t.Helper()
		schema := openAPIFields(t, name, schemas[name])
		return openAPIFields(t, name+".properties", schema["properties"])
	}
	input := openAPIFields(t, "ShortProceedsAdjustment", schemas["ShortProceedsAdjustment"])
	if strings.TrimSpace(input["type"]) != `type: [object, "null"]` ||
		!strings.Contains(properties("AdjustmentRequest")["shortProceeds"], `$ref: "#/components/schemas/ShortProceedsAdjustment"`) {
		t.Fatal("shortProceeds input must accept null")
	}
	request := openAPIFields(t, "Adjustment.request", properties("Adjustment")["request"])
	echo := openAPIFields(t, "Adjustment.request.properties", request["properties"])
	proceeds := openAPIFields(t, "Adjustment.request.shortProceeds", echo["shortProceeds"])
	if strings.TrimSpace(request["$ref"]) != `$ref: "#/components/schemas/AdjustmentRequest"` ||
		strings.TrimSpace(proceeds["type"]) != "type: object" {
		t.Fatal("echoed shortProceeds must be an object when present")
	}
}

func TestOpenAPIAssetRegistration(t *testing.T) {
	spec := string(openapiSpec)
	params, ok := openAPIComponents(strings.Split(spec, "\n"), "parameters")
	if !ok || !strings.Contains(params["MissingAsset"], "required: true") ||
		strings.Contains(params["MissingAssetOptional"], "required: true") {
		t.Fatal("missingAsset must distinguish required and conditional writes")
	}
	want := map[string]string{
		"POST /limits/position":                       "WriteIdentityMissingError",
		"PUT /limits/position":                        "WriteIdentityMissingError",
		"POST /accounts/{code}/adjustments":           "WriteIdentityMissingError",
		"PUT /accounts/{code}/balances/realized-pnl":  "WriteIdentityMissingError",
		"PUT /market-data/instances/{id}/instruments": "AssetMissingOrNotFoundError",
		"PUT /trading/connections/{id}/instruments":   "AssetMissingOrNotFoundError",
	}
	responses, _ := openAPIComponents(strings.Split(spec, "\n"), "responses")
	for _, description := range []string{params["MissingAsset"], responses["WriteIdentityMissingError"]} {
		if !strings.Contains(description, "For applyAdjustment only") ||
			!strings.Contains(description, "shortProceeds currency") || !strings.Contains(description, "even with create") {
			t.Fatalf("missing proceeds registration exception: %s", description)
		}
	}
	for _, op := range openAPIOperations(spec) {
		key := op.Method + " " + op.Path
		response, required := want[key]
		if !required {
			continue
		}
		body := strings.Join(op.Lines, "\n")
		if !strings.Contains(body, `parameters/MissingAsset"`) ||
			!strings.Contains(body, "\"404\":\n          $ref: \"#/components/responses/"+response+"\"") ||
			!strings.Contains(responses[response], "schemas/AssetMissingError") {
			t.Errorf("%s must require missingAsset and describe asset_missing", key)
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Fatalf("missing operations: %v", want)
	}
}

func TestOpenAPIArchivedConflicts(t *testing.T) {
	spec := string(openapiSpec)
	responses, ok := openAPIComponents(strings.Split(spec, "\n"), "responses")
	if !ok {
		t.Fatal("OpenAPI responses are missing")
	}
	operations := make(map[string]string)
	for _, op := range openAPIOperations(spec) {
		operations[op.Method+" "+op.Path] = strings.Join(op.Lines, "\n")
	}
	check := func(route, response string, required ...string) {
		t.Helper()
		ref := "        \"409\":\n          $ref: \"#/components/responses/" + response + "\""
		if !strings.Contains(operations[route], ref) {
			t.Errorf("%s: missing 409 %s", route, response)
		}
		body := responses[response]
		for _, part := range append(required, "`conflict`", "#/components/schemas/Error") {
			if !strings.Contains(body, part) {
				t.Errorf("%s: 409 missing %s", route, part)
			}
		}
	}
	const group = "PUT /accounts/{code}/group"
	if !strings.Contains(operations[group], "archived account returns 409 `conflict`") {
		t.Errorf("%s: missing archived account refusal", group)
	}
	check(group, "AccountGroupConflictError", "`currency_change_blocked`", "`accounts_not_managed`",
		"anyOf:", "#/components/schemas/CurrencyChangeBlockedError")
	check("PUT /accounts/{code}/currency", "CurrencyChangeBlockedOrArchivedError",
		"anyOf:", "#/components/schemas/CurrencyChangeBlockedError")
	check("PUT /account-mode", "AccountSetConflictError", "`accounts_not_managed`", "an archived account")
	for _, path := range []string{"rate", "order-size", "position"} {
		check("POST /limits/"+path, "LimitExistsError", "`limit_exists`")
	}
	for _, axis := range []string{"", "unrealized-", "total-"} {
		path := "/limits/spot-funds-" + axis + "pnl-bounds"
		check("POST "+path, "LimitExistsOrPnlBoundCurrencyMismatchError", "`limit_exists`", "pnl_bound_currency_mismatch")
		check("PUT "+path, "PnlBoundCurrencyMismatchError", "pnl_bound_currency_mismatch")
	}
}

// One PositionLimit schema serves the request, the write answer and the list
// items; both ceilings are required as an unset one is the empty string.
func TestOpenAPIPositionCeilingsContract(t *testing.T) {
	lines := strings.Split(string(openapiSpec), "\n")
	schemas, ok := openAPIComponents(lines, "schemas")
	if !ok {
		t.Fatal("OpenAPI schemas are missing")
	}
	requests, ok := openAPIComponents(lines, "requestBodies")
	if !ok {
		t.Fatal("OpenAPI request bodies are missing")
	}
	responses, ok := openAPIComponents(lines, "responses")
	if !ok {
		t.Fatal("OpenAPI responses are missing")
	}
	const ref = `"#/components/schemas/PositionLimit"`
	for _, tc := range []struct{ name, body, declaration string }{
		{"required ceilings", schemas["PositionLimit"], "required: [scope, asset, maxPosition, maxShort]"},
		{"long ceiling", schemas["PositionLimit"], "\n        maxPosition:\n"},
		{"short ceiling", schemas["PositionLimit"], "\n        maxShort:\n"},
		{"list ceilings", schemas["Policy"], "required: [maxPosition, maxShort]"},
		{"list short ceiling", schemas["Policy"], "\n                maxShort:\n"},
		{"request", requests["PositionLimitWrite"], ref},
		{"write answer", responses["PositionLimitWriteResult"], ref},
		{"account limits", schemas["AccountLimits"], ref},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(tc.body, tc.declaration) {
				t.Fatalf("missing declaration %q", tc.declaration)
			}
		})
	}
}

func TestOpenAPIOrderSizeModesContract(t *testing.T) {
	spec := string(openapiSpec)
	lines := strings.Split(spec, "\n")
	schemas, ok := openAPIComponents(lines, "schemas")
	if !ok {
		t.Fatal("OpenAPI schemas are missing")
	}
	requests, ok := openAPIComponents(lines, "requestBodies")
	if !ok {
		t.Fatal("OpenAPI request bodies are missing")
	}
	for _, tc := range []struct{ name, body, declaration string }{
		{"optional request mode", schemas["OrderSizeLimit"], "required: [scope, asset, maxQuantity, maxNotional]"},
		{"order-size mode property", schemas["OrderSizeLimit"], "mode:"},
		{"order-size mode schema", schemas["OrderSizeLimit"], `"#/components/schemas/LimitBarrierMode"`},
		{"barrier modes", schemas["LimitBarrierMode"], `enum: [reject, review_without_hold, review_with_hold, ""]`},
		{"barrier mode default", schemas["LimitBarrierMode"], "default: reject"},
		{"write request schema", requests["OrderSizeLimitWrite"], `"#/components/schemas/OrderSizeLimit"`},
		{"required list mode", schemas["Policy"], "required: [kind, mode, scope, account, accountGroup, asset, values]"},
		{"nullable list mode", schemas["Policy"], `type: [string, "null"]`},
		{"list modes", schemas["Policy"], "enum: [reject, review_without_hold, review_with_hold, null]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(tc.body, tc.declaration) {
				t.Fatalf("missing declaration %q", tc.declaration)
			}
		})
	}
	checked := 0
	for _, operation := range openAPIOperations(spec) {
		if operation.Path != "/limits" || (operation.Method != "GET" && operation.Method != "DELETE") {
			continue
		}
		checked++
		body := strings.Join(operation.Lines, "\n")
		for _, declaration := range []string{"- name: mode", "enum: [reject, review_without_hold, review_with_hold]", `"422":`} {
			if !strings.Contains(body, declaration) {
				t.Errorf("%s /limits: missing %q", operation.Method, declaration)
			}
		}
	}
	if checked != 2 {
		t.Fatalf("checked %d limit operations, want 2", checked)
	}
}

// TestOpenAPIBrowserGuardsContract holds the refusals every operation
// documents before its handler runs: the access resolver's 401 and its 403
// wrong_token, which answer every operation in token mode; 503 setup_required
// until first-run setup completes; the Host guard,
// which answers every operation; and the Origin and JSON-body guards, which
// answer the unsafe ones only. The API token's security scheme is required
// globally.
func TestOpenAPIBrowserGuardsContract(t *testing.T) {
	safe, unsafe, problems := browserGuardProblems(string(openapiSpec))
	if len(problems) > 0 {
		t.Fatalf("OpenAPI browser guard declarations, %d safe and %d unsafe operations checked:\n%s",
			safe, unsafe, strings.Join(problems, "\n"))
	}
	t.Logf("checked %d safe and %d unsafe operations", safe, unsafe)
}

// TestOpenAPIBrowserGuardsContractBites feeds the same check specs with one
// declaration removed or added, and requires each to be refused.
func TestOpenAPIBrowserGuardsContractBites(t *testing.T) {
	spec := string(openapiSpec)
	const (
		getStatus  = "\n  /status:\n    get:\n"
		getHealth  = "\n  /health:\n    get:\n"
		postExport = "\n  /backup/export:\n    post:\n"
	)
	for _, tc := range []struct {
		name string
		spec string
		want string
	}{
		{"empty spec", "", "no operations found"},
		{"GET without 401", editOperation(t, spec, getStatus, unauthorizedResponse, ""),
			"GET /status: no 401 response"},
		{"POST without 401", editOperation(t, spec, postExport, unauthorizedResponse, ""),
			"POST /backup/export: no 401 response"},
		{"401 to a missing component", editOperation(t, spec, getStatus, "UnauthorizedError", "UnauthorizedErrors"),
			"GET /status: 401 references missing components/responses/UnauthorizedErrors"},
		{"401 without the challenge", strings.Replace(spec, "        WWW-Authenticate:\n", "        X-Challenge:\n", 1),
			"components/responses/UnauthorizedError does not name WWW-Authenticate"},
		{"403 without wrong_token", strings.Replace(spec,
			"(`host_not_allowed`), or it carries the agent token, which is accepted\n        only on `/mcp` (`wrong_token`).",
			"(`host_not_allowed`).", 1),
			"GET /status: 403 does not name wrong_token"},
		{"no global security", strings.Replace(spec, bearerSecurity, "\n", 1),
			"no global bearerAuth security requirement"},
		{"no bearer scheme", strings.Replace(spec, bearerScheme, "\n", 1),
			"no components/securitySchemes/bearerAuth bearer scheme"},
		{"GET without 403", editOperation(t, spec, getStatus, foreignHostResponse, ""),
			"GET /status: no 403 response"},
		{"GET without 503", editOperation(t, spec, getHealth, setupRequiredResponse, ""),
			"GET /health: no 503 response"},
		{"503 to a missing component", editOperation(t, spec, getHealth, "SetupRequiredError", "SetupRequiredErrors"),
			"GET /health: 503 references missing components/responses/SetupRequiredErrors"},
		{"503 component without setup_required", strings.Replace(spec,
			"Officer is not set up yet (`setup_required`); every operation",
			"Officer is not set up yet; every operation", 1),
			"GET /health: 503 does not name setup_required"},
		{"inline 503 without setup_required", editOperation(t, spec, getStatus, "`setup_required`", "setup unfinished"),
			"GET /status: 503 does not name setup_required"},
		{"POST without 415", editOperation(t, spec, postExport, mediaTypeResponse, ""),
			"POST /backup/export: no 415 response"},
		{"GET with 415", editOperation(t, spec, getStatus, foreignHostResponse, foreignHostResponse+mediaTypeResponse),
			"GET /status: documents 415"},
		{"403 to a missing component", editOperation(t, spec, getStatus, "ForeignHostError", "ForeignHostErrors"),
			"GET /status: 403 references missing components/responses/ForeignHostErrors"},
		{"no components/responses", strings.Replace(spec, "\n  responses:\n", "\n  missing:\n", 1),
			"no components/responses section"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, problems := browserGuardProblems(tc.spec)
			for _, problem := range problems {
				if strings.Contains(problem, tc.want) {
					return
				}
			}
			t.Fatalf("problems %q do not contain %q", problems, tc.want)
		})
	}
}

// editOperation replaces the first occurrence of old after header with
// replacement, requiring that occurrence to lie inside the operation's path.
func editOperation(t *testing.T, spec, header, old, replacement string) string {
	t.Helper()
	start := strings.Index(spec, header)
	if start < 0 {
		t.Fatalf("operation header %q is missing from the spec", header)
	}
	start += len(header)
	end := len(spec)
	if next := strings.Index(spec[start:], "\n  /"); next >= 0 {
		end = start + next
	}
	at := strings.Index(spec[start:end], old)
	if at < 0 {
		t.Fatalf("%q is missing from the operation after %q", old, header)
	}
	at += start
	return spec[:at] + replacement + spec[at+len(old):]
}

// browserGuardProblems checks the operations openAPIOperations reads and
// returns how many safe and unsafe operations it found with one message per
// missing or forbidden declaration. A safe method is one the Origin and
// JSON-body guards let through unchecked: GET, HEAD and OPTIONS; the Host guard
// checks every method. The operationId lines of the paths section are counted
// apart from the walker, so an operation it misses is reported.
func browserGuardProblems(spec string) (safe, unsafe int, problems []string) {
	lines := strings.Split(spec, "\n")
	components, found := openAPIComponents(lines, "responses")
	if !found {
		problems = append(problems, "no components/responses section")
	}
	if !strings.Contains(components["UnsupportedMediaTypeError"], "unsupported_media_type") {
		problems = append(problems, "components/responses/UnsupportedMediaTypeError does not name unsupported_media_type")
	}
	for _, name := range []string{"`unauthorized`", "WWW-Authenticate:"} {
		if !strings.Contains(components["UnauthorizedError"], name) {
			problems = append(problems, "components/responses/UnauthorizedError does not name "+
				strings.Trim(name, "`:"))
		}
	}
	if !strings.Contains(spec, bearerSecurity) {
		problems = append(problems, "no global bearerAuth security requirement")
	}
	if !strings.Contains(spec, bearerScheme) {
		problems = append(problems, "no components/securitySchemes/bearerAuth bearer scheme")
	}
	for _, operation := range openAPIOperations(spec) {
		isSafe := operation.Method == "GET" || operation.Method == "HEAD" || operation.Method == "OPTIONS"
		if isSafe {
			safe++
		} else {
			unsafe++
		}
		problems = append(problems,
			operationGuardProblems(operation.Method+" "+operation.Path, isSafe, operation.Lines, components)...)
	}
	operationIDs := 0
	for _, line := range lines {
		if line == "components:" {
			break
		}
		if strings.HasPrefix(line, "      operationId:") {
			operationIDs++
		}
	}
	switch {
	case safe+unsafe == 0:
		problems = append(problems, "no operations found")
	case safe+unsafe != operationIDs:
		problems = append(problems, fmt.Sprintf("%d safe and %d unsafe operations found, but %d operationId lines",
			safe, unsafe, operationIDs))
	}
	return safe, unsafe, problems
}

// operationGuardProblems checks the 401, 403, 415 and 503 responses of one
// operation, given the lines nested under its method key.
func operationGuardProblems(name string, safe bool, operation []string, components map[string]string) []string {
	var responses map[string]string
	for i, line := range operation {
		if line == "      responses:" {
			responses = childBlocks(nestedLines(operation, i), 8)
		}
	}
	var problems []string
	unauthorized, hasUnauthorized := responses["401"]
	unauthorized, missing := resolveComponentRef(unauthorized, components, "responses")
	switch {
	case !hasUnauthorized:
		problems = append(problems, name+": no 401 response")
	case missing != "":
		problems = append(problems, name+": 401 references missing components/responses/"+missing)
	case !strings.Contains(unauthorized, "`unauthorized`"):
		problems = append(problems, name+": 401 does not name unauthorized")
	}
	setupRequired, hasSetupRequired := responses["503"]
	setupRequired, missing = resolveComponentRef(setupRequired, components, "responses")
	switch {
	case !hasSetupRequired:
		problems = append(problems, name+": no 503 response")
	case missing != "":
		problems = append(problems, name+": 503 references missing components/responses/"+missing)
	case !strings.Contains(setupRequired, "`setup_required`"):
		problems = append(problems, name+": 503 does not name setup_required")
	}
	forbidden, hasForbidden := responses["403"]
	forbidden, missing = resolveComponentRef(forbidden, components, "responses")
	if !hasForbidden {
		problems = append(problems, name+": no 403 response")
	} else if missing != "" {
		return append(problems, name+": 403 references missing components/responses/"+missing)
	} else {
		for _, code := range []string{"host_not_allowed", "wrong_token"} {
			if !strings.Contains(forbidden, code) {
				problems = append(problems, name+": 403 does not name "+code)
			}
		}
	}
	unsupported, hasUnsupported := responses["415"]
	if safe {
		if hasUnsupported {
			problems = append(problems, name+": documents 415, which only an unsafe operation answers")
		}
		return problems
	}
	if hasForbidden && !strings.Contains(forbidden, "origin_not_allowed") {
		problems = append(problems, name+": 403 does not name origin_not_allowed")
	}
	if !hasUnsupported {
		problems = append(problems, name+": no 415 response")
	} else if !strings.Contains(unsupported, unsupportedMediaTypeRef) {
		problems = append(problems, name+": 415 does not reference UnsupportedMediaTypeError")
	}
	return problems
}

// resolveComponentRef returns the text of the entry in the component section the
// block references, or the block itself when it is inline. When the
// referenced entry does not exist it returns its name as missing.
func resolveComponentRef(block string, components map[string]string, section string) (text, missing string) {
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "- ")
		if ref, ok := strings.CutPrefix(line, `$ref: "#/components/`+section+`/`); ok {
			name := strings.TrimSuffix(ref, `"`)
			text, found := components[name]
			if !found {
				return "", name
			}
			return text, ""
		}
	}
	return block, ""
}

// openAPIComponents maps each name in a component section to its text,
// and reports whether the section was found.
func openAPIComponents(lines []string, section string) (map[string]string, bool) {
	inComponents := false
	for i, line := range lines {
		switch {
		case line == "components:":
			inComponents = true
		case inComponents && line == "  "+section+":":
			return childBlocks(nestedLines(lines, i), 4), true
		}
	}
	return nil, false
}

// openAPIOperation is one method key under a path of the spec's paths section.
type openAPIOperation struct {
	Method string   // upper-cased
	Path   string   // the path key, without its colon
	Lines  []string // the lines nested under the method key
}

// openAPIOperations reads the operations under paths line by line, over the
// spec's fixed indentation: the section ends at components:, a path is a line
// starting with two spaces and /, and an operation is an HTTP method key at
// four spaces.
func openAPIOperations(spec string) []openAPIOperation {
	lines := strings.Split(spec, "\n")
	var operations []openAPIOperation
	path := ""
	for i, line := range lines {
		if line == "components:" {
			break
		}
		key := strings.TrimSuffix(strings.TrimSpace(line), ":")
		switch {
		case strings.HasPrefix(line, "  /"):
			path = key
		case indentOf(line) == 4 && isHTTPMethod(key):
			operations = append(operations, openAPIOperation{
				Method: strings.ToUpper(key), Path: path, Lines: nestedLines(lines, i),
			})
		}
	}
	return operations
}

func isHTTPMethod(key string) bool {
	switch key {
	case "get", "put", "post", "delete", "options", "head", "patch", "trace":
		return true
	}
	return false
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// nestedLines returns the lines nested under lines[i]: the following lines up
// to the first non-blank one that is not indented deeper than lines[i].
func nestedLines(lines []string, i int) []string {
	end := i + 1
	for end < len(lines) && (strings.TrimSpace(lines[end]) == "" || indentOf(lines[end]) > indentOf(lines[i])) {
		end++
	}
	return lines[i+1 : end]
}

// childBlocks maps the key of each line at exactly the given indent to the
// text of that line and the deeper lines under it.
func childBlocks(lines []string, indent int) map[string]string {
	blocks := map[string]string{}
	key := ""
	for _, line := range lines {
		switch {
		case strings.TrimSpace(line) == "":
		case indentOf(line) == indent:
			key = strings.Trim(strings.TrimSuffix(strings.TrimSpace(line), ":"), `"`)
			blocks[key] = line
		case key != "":
			blocks[key] += "\n" + line
		}
	}
	return blocks
}

func openAPIFields(t *testing.T, name, block string) map[string]string {
	t.Helper()
	if block == "" {
		t.Fatalf("OpenAPI %s is missing", name)
	}
	children := nestedLines(strings.Split(block, "\n"), 0)
	result := map[string]string{}
	childIndent := -1
	for i, line := range children {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if childIndent == -1 {
			childIndent = indentOf(line)
		}
		if indentOf(line) != childIndent {
			continue
		}
		key, _, found := strings.Cut(strings.TrimSpace(line), ":")
		if !found {
			t.Fatalf("OpenAPI %s has an invalid mapping: %s", name, line)
		}
		key = strings.Trim(key, `"'`)
		if _, exists := result[key]; exists {
			t.Fatalf("OpenAPI %s has a repeated key: %s", name, key)
		}
		result[key] = strings.Join(append([]string{line}, nestedLines(children, i)...), "\n")
	}
	return result
}

func openAPIValue(block string) string {
	header, _, _ := strings.Cut(block, "\n")
	_, scalar, _ := strings.Cut(header, ":")
	return strings.Trim(strings.TrimSpace(scalar), `"'`)
}

func openAPIList(t *testing.T, name, block string) []string {
	t.Helper()
	if block == "" {
		t.Fatalf("OpenAPI %s is missing", name)
	}
	var result []string
	children := nestedLines(strings.Split(block, "\n"), 0)
	scalar := strings.TrimSpace(strings.Join(append([]string{openAPIValue(block)}, children...), " "))
	if strings.HasPrefix(scalar, "[") && strings.HasSuffix(scalar, "]") {
		for _, item := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(scalar, "["), "]"), ",") {
			if strings.TrimSpace(item) != "" {
				result = append(result, strings.Trim(strings.TrimSpace(item), `"'`))
			}
		}
	} else {
		if openAPIValue(block) != "" || len(children) == 0 {
			t.Fatalf("OpenAPI %s has an invalid list: %s", name, block)
		}
		for _, line := range children {
			if strings.TrimSpace(line) == "" {
				continue
			}
			item, found := strings.CutPrefix(strings.TrimSpace(line), "- ")
			if !found {
				t.Fatalf("OpenAPI %s has an invalid list item: %s", name, line)
			}
			result = append(result, strings.Trim(strings.TrimSpace(item), `"'`))
		}
		if len(result) == 0 {
			t.Fatalf("OpenAPI %s has no list items", name)
		}
	}
	slices.Sort(result)
	return result
}
