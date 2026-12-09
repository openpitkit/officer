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
	"encoding/json"
	"strings"
	"testing"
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
