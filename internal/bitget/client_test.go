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

package bitget

import (
	"context"
	"encoding/json"
	"github.com/coder/websocket"
	"go.openpit.dev/officer/internal/vendorhttp"
	"strconv"
	"testing"
	"time"
)

type frameWriter struct{ data []byte }

func (w *frameWriter) Write(_ context.Context, _ websocket.MessageType, data []byte) error {
	w.data = data
	return nil
}
func TestBitgetLoginSeconds(t *testing.T) {
	c, err := NewClient("", `{"apiKey":"sample","apiSecret":"secret","passphrase":"pass"}`, false)
	if err != nil {
		t.Fatal(err)
	}
	var w frameWriter
	before := time.Now().Unix()
	if err := c.Login(t.Context(), &w); err != nil {
		t.Fatal(err)
	}
	var frame struct {
		Op   string `json:"op"`
		Args []struct {
			Timestamp string `json:"timestamp"`
			Sign      string `json:"sign"`
		} `json:"args"`
	}
	if err := json.Unmarshal(w.data, &frame); err != nil {
		t.Fatal(err)
	}
	if frame.Op != "login" || len(frame.Args) != 1 {
		t.Fatalf("invalid login: %s", w.data)
	}
	ts, err := strconv.ParseInt(frame.Args[0].Timestamp, 10, 64)
	if err != nil || ts < before || ts > time.Now().Unix() || frame.Args[0].Sign != vendorhttp.SignBase64(frame.Args[0].Timestamp+"GET/user/verify", "secret") {
		t.Fatal("invalid timestamp or signature")
	}
}
