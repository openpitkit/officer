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
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"go.openpit.dev/officer/framework/domain"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"strings"
)

func decimalDigit(ch rune) bool {
	return ch >= '0' && ch <= '9'
}

func isDecimalID(id string) bool {
	if id == "" {
		return false
	}
	for _, char := range id {
		if !decimalDigit(char) {
			return false
		}
	}
	return true
}

func spotClientID(coid string) (string, error) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(coid)
	if err != nil || len(raw) != domain.ExternalIDByteLen ||
		len(coid) != domain.ExternalIDStringLen {
		return "", fmt.Errorf("%w: client order id must encode exactly 16 bytes",
			fwtrading.ErrRejected)
	}
	return hex.EncodeToString(raw), nil
}

func spotOfficerID(clOrdID string) (string, bool) {
	if len(clOrdID) != 32 || clOrdID != strings.ToLower(clOrdID) {
		return "", false
	}
	raw, err := hex.DecodeString(clOrdID)
	if err != nil {
		return "", false
	}
	id, err := domain.GeneratedExternalIDFromBytes(raw)
	return string(id), err == nil
}
