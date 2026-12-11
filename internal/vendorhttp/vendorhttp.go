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

// Package vendorhttp shares redirect refusal, request errors and hex
// HMAC-SHA256 signing for vendor clients. Redactors come from
// secret.CredentialRedactor.
package vendorhttp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"

	"github.com/coder/websocket"
)

// StreamWriter is the write half of a stream connection, satisfied by
// *websocket.Conn.
type StreamWriter interface {
	Write(ctx context.Context, typ websocket.MessageType, p []byte) error
}

// DialStream opens url, which carries no credential. ctx bounds the dial.
// Redirects are refused as for REST so an authentication frame cannot reach
// a host a redirect chose.
func DialStream(ctx context.Context, vendor, url string) (*websocket.Conn, error) {
	conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPClient: &http.Client{CheckRedirect: RefuseRedirect},
	})
	if err != nil {
		return nil, fmt.Errorf("%s: dial stream: %w", vendor, err)
	}
	return conn, nil
}

// SignBase64 returns the Base64 HMAC-SHA256 used by OKX and Bitget.
func SignBase64(payload, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// SignHex returns the lowercase hex HMAC-SHA256 of payload keyed by secret.
func SignHex(payload, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// RefuseRedirect returns the redirect response without following its Location.
func RefuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// CopyClient copies client and overwrites its redirect policy. Nil stays nil.
func CopyClient(client *http.Client) *http.Client {
	if client == nil {
		return nil
	}
	copy := *client
	copy.CheckRedirect = RefuseRedirect
	return &copy
}

type requestError struct {
	message string
	cause   error
}

func (e *requestError) Error() string { return e.message }
func (e *requestError) Unwrap() error { return e.cause }

// Wrap redacts the request message and retains the raw error as its cause.
// The caller must supply its connection's non-nil credential redactor.
func Wrap(redactor *strings.Replacer, vendor, operation string, err error) error {
	return NewRequestError(redactor.Replace(vendor+": "+operation+": "+err.Error()), err)
}

// NewRequestError retains an already redacted message and a caller-chosen cause.
func NewRequestError(message string, cause error) error {
	return &requestError{message: message, cause: cause}
}
