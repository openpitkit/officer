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

package kraken

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.openpit.dev/officer/internal/vendorhttp"
)

// Public test vector from Kraken's Spot REST Authentication guide.
func TestKrakenSignature(t *testing.T) {
	secret, err := base64.StdEncoding.DecodeString("kQH5HW/8p1uGOVjbgWA7FunAmGO8lsSUXNsu3eow76sz84Q18fWxnyRzBHCd3pd5nE9qa99HAZtuZuj6F1huXg==")
	if err != nil {
		t.Fatal(err)
	}
	sig := signature(secret, "/0/private/AddOrder", "1616492376594", "nonce=1616492376594&ordertype=limit&pair=XBTUSD&price=37500&type=buy&volume=1.25")
	if sig != "4/dpxb3iT4tp/ZCVEwSnEsLxx0bqyhLpdfOpc6fn7OR8+UClSV5n9E6aSS8MPtnRfp32bAb0nmbRn6H8ndwLUQ==" {
		t.Error("wrong signature")
	}
}

func TestKrakenRefusals(t *testing.T) {
	for _, tc := range []struct {
		code    string
		refused bool
	}{
		{"EAccount:Invalid permissions", true},
		{"EAccount:Invalid permissions:trade", true},
		{"EAccount:Invalid permissions unexpected", false},
		{"ETrade:Invalid request", true},
		{"EAuth:Account temporary disabled", true},
		{"EAuth:Account unconfirmed", true},
		{"EAuth:Rate limit exceeded", true},
		{"EAuth:Too many requests", true},
		{"EOrder:Scheduled orders limit exceeded", true},
		{"EOrder:Positions limit exceeded", true},
		{"EOrder:Reduce only:No position exists", true},
		{"EOrder:Reduce only:Position is closed", false},
		{"EService:Deadline elapsed", false},
		{"EService:Unavailable", false},
		{"EGeneral:Internal error:5", false},
		{"EGeneral:Invalid arguments:api-key-marker", true},
		{"EGeneral:Invalid arguments:c2VjcmV0", true},
		{"EGeneral:Invalid arguments:request-signature", true},
		{"EGeneral:Invalid arguments:" + strings.Repeat("x", vendorhttp.ErrorBodyLimit+1), true},
	} {
		t.Run(tc.code[:min(len(tc.code), 75)], func(t *testing.T) {
			signed := make(chan string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requestSignature := r.Header.Get("API-Sign")
				signed <- requestSignature
				code := strings.ReplaceAll(tc.code, "request-signature", requestSignature)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": []string{code}})
			}))
			defer srv.Close()
			c, err := NewClient(srv.URL, `{"apiKey":"api-key-marker","apiSecret":"c2VjcmV0"}`)
			if err != nil {
				t.Fatal(err)
			}
			err = c.Private(t.Context(), "AddOrder", nil, &struct{}{})
			var refusal Refusal
			if err == nil || errors.As(err, &refusal) != tc.refused {
				t.Fatalf("refusal=%t", errors.As(err, &refusal))
			}
			if strings.Contains(err.Error(), "api-key-marker") || strings.Contains(err.Error(), "c2VjcmV0") || strings.Contains(err.Error(), <-signed) || len(err.Error()) > 1024 {
				t.Fatal("unsafe refusal text")
			}
		})
	}
}
