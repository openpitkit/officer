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

package trading

import (
	"encoding/json"
	"strings"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/secret"
)

// ConnectionSettings returns only recognized, well-formed public values.
// The backend uses the same keys to display settings and report stored secrets.
func ConnectionSettings(c domain.TradingConnection) map[string]any {
	var values map[string]any
	if err := json.Unmarshal([]byte(c.Credentials), &values); err != nil {
		return nil
	}
	settings := make(map[string]any)
	for key, value := range values {
		text, isText := value.(string)
		switch c.Provider {
		case domain.TradingProviderIB:
			if key == "host" && isText && strings.TrimSpace(text) != "" {
				settings[key] = value
			}
			if _, ok := value.(float64); ok && (key == "port" || key == "clientId") {
				settings[key] = value
			}
		case domain.TradingProviderOKX:
			if key == "site" && isText && strings.TrimSpace(text) != "" {
				settings[key] = value
			}
		case domain.TradingProviderOpenAlgo:
			if isText && (key == "url" || key == "wsUrl") {
				if _, ok := secret.CredentialFreeURL(text); ok {
					settings[key] = value
				}
			}
		}
	}
	if len(settings) == 0 {
		return nil
	}
	return settings
}

// ConnectionRedactor masks secrets in provider text, preserving public settings.
func ConnectionRedactor(c domain.TradingConnection) (map[string]bool, *secret.Redactor, error) {
	settings := ConnectionSettings(c)
	keys := make([]string, 0, len(settings))
	for key := range settings {
		keys = append(keys, key)
	}
	return secret.CredentialRedactor(c.Credentials, keys...)
}
