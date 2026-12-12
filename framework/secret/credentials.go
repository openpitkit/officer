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

package secret

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// CredentialFreeURL reports an absolute address that carries no credential
// material: no user info, query or fragment. It trims surrounding whitespace
// before parsing, as credential parsers do.
func CredentialFreeURL(value string) (*url.URL, bool) {
	if strings.TrimSpace(value) == "" {
		return nil, false
	}
	address, err := url.Parse(strings.TrimSpace(value))
	if err != nil || !address.IsAbs() || address.Host == "" ||
		address.User != nil || address.RawQuery != "" || address.ForceQuery ||
		strings.Contains(value, "#") {
		return nil, false
	}
	return address, true
}

// CredentialRedactor reports non-empty secret fields and collects their
// string values, including those nested in structured credentials. Only
// explicitly named top-level settings are excluded.
func CredentialRedactor(credentials string, settings ...string) (map[string]bool, *Redactor, error) {
	var values map[string]any
	if err := json.Unmarshal([]byte(credentials), &values); err != nil || values == nil {
		return nil, nil, fmt.Errorf("secret: stored credentials are not a JSON object")
	}
	secrets := make(map[string]bool)
	var credentialStrings []string
	var redact func(any)
	redact = func(value any) {
		switch v := value.(type) {
		case string:
			// A blank value holds no secret; redacting it would garble the
			// whitespace of every message that names the refused member.
			// Providers trim a value before use, so a venue echoes it
			// trimmed; the trimmed value also covers the padded one.
			if v = strings.TrimSpace(v); v != "" {
				credentialStrings = append(credentialStrings, v)
			}
		case []any:
			for _, item := range v {
				redact(item)
			}
		case map[string]any:
			for _, item := range v {
				redact(item)
			}
		}
	}
	for key, value := range values {
		if slices.Contains(settings, key) {
			continue
		}
		set := value != nil
		switch v := value.(type) {
		case string:
			set = strings.TrimSpace(v) != ""
		case []any:
			set = len(v) > 0
		case map[string]any:
			set = len(v) > 0
		}
		if set {
			secrets[key] = true
		}
		redact(value)
	}
	redactor, err := NewRedactor(credentialStrings...)
	return secrets, redactor, err
}

// Redactor holds the wire spellings of a connection's credentials.
type Redactor struct {
	spellings []string
}

// NewRedactor collects raw, quoted and URL-encoded representations of the
// given secrets. All patterns are immutable after construction.
func NewRedactor(values ...string) (*Redactor, error) {
	spellings := make(map[string]bool)
	for _, value := range values {
		if value == "" {
			continue
		}
		spellings[value] = true
		for _, encoded := range []string{url.QueryEscape(value), url.PathEscape(value)} {
			spellings[encoded] = true
			spellings[url.QueryEscape(encoded)] = true
			spellings[url.PathEscape(encoded)] = true
		}
		for _, quoted := range []string{strconv.Quote(value), strconv.QuoteToASCII(value)} {
			spellings[quoted[1:len(quoted)-1]] = true
		}
		for _, escapeHTML := range []bool{true, false} {
			var quoted bytes.Buffer
			encoder := json.NewEncoder(&quoted)
			encoder.SetEscapeHTML(escapeHTML)
			if err := encoder.Encode(value); err != nil {
				return nil, fmt.Errorf("secret: encode stored credential: %w", err)
			}
			// Encode writes the quoted string and a newline.
			spellings[string(quoted.Bytes()[1:quoted.Len()-2])] = true
		}
	}
	r := &Redactor{spellings: make([]string, 0, len(spellings))}
	for spelling := range spellings {
		r.spellings = append(r.spellings, spelling, normalizePercentEscapes(spelling))
	}
	return r, nil
}

// Fold only hexadecimal digits of single and double URL escapes. Byte
// positions are unchanged, so the surrounding diagnostic stays verbatim.
func normalizePercentEscapes(text string) string {
	if !strings.Contains(text, "%") {
		return text
	}
	buf := []byte(text)
	for i := 0; i+2 < len(buf); i++ {
		if buf[i] != '%' {
			continue
		}
		start := i + 1
		if i+4 < len(buf) && buf[i+1] == '2' && buf[i+2] == '5' {
			start += 2
		}
		for j := start; j < start+2; j++ {
			if buf[j] >= 'a' && buf[j] <= 'f' {
				buf[j] -= 'a' - 'A'
			}
		}
	}
	return string(buf)
}

// Replace merges overlapping matches against the original text. Replacing a
// shorter match first could erase the start of another secret and reveal its tail.
func (r *Redactor) Replace(text string) string {
	if len(r.spellings) == 0 {
		return text
	}
	var ends []int
	for _, search := range []string{text, normalizePercentEscapes(text)} {
		for _, spelling := range r.spellings {
			for offset := 0; offset < len(search); {
				index := strings.Index(search[offset:], spelling)
				if index < 0 {
					break
				}
				if ends == nil {
					ends = make([]int, len(text))
				}
				start := offset + index
				ends[start] = max(ends[start], start+len(spelling))
				offset = start + 1
			}
		}
	}
	if ends == nil {
		return text
	}
	var out strings.Builder
	end := 0
	for start, stop := range ends {
		if stop == 0 {
			continue
		}
		if start >= end {
			out.WriteString(text[end:start])
			out.WriteString("[redacted]")
		}
		end = max(end, stop)
	}
	out.WriteString(text[end:])
	return out.String()
}

// ErrorText preserves a nil diagnostic attribute and hides the error chain.
func (r *Redactor) ErrorText(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(r.Replace(err.Error()))
}
