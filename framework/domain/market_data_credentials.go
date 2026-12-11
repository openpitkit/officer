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

package domain

import (
	"encoding/json"
	"slices"
	"strings"
)

// HasMarketDataSecret applies the same exposure rule before and during sealing.
// Opaque feeds (including BYO) have no known public settings. A malformed
// stored value still needs the operator's attention after sealing.
func HasMarketDataSecret(provider, credentials string) bool {
	if strings.TrimSpace(credentials) == "" {
		return false
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(credentials))
	decoder.UseNumber()
	if !json.Valid([]byte(credentials)) || decoder.Decode(&value) != nil {
		return true
	}
	fields, object := value.(map[string]any)
	if !object {
		return hasCredentialValue(value)
	}
	var settings []string
	switch provider {
	case MarketDataProviderIB:
		settings = []string{"host", "port", "clientId", "marketDataType", "contracts"}
	case MarketDataProviderBybit:
		settings = []string{"category"}
	case MarketDataProviderOANDA:
		settings = []string{"accountID", "environment"}
	case MarketDataProviderOpenAlgo:
		settings = []string{"url", "wsUrl"}
	}
	for name, member := range fields {
		if !slices.Contains(settings, name) && hasCredentialValue(member) {
			return true
		}
	}
	return false
}

func hasCredentialValue(value any) bool {
	switch value := value.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(value) != ""
	case []any:
		return len(value) != 0
	case map[string]any:
		return len(value) != 0
	default:
		return true
	}
}
