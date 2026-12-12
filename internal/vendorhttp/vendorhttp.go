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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"

	"github.com/coder/websocket"

	"go.openpit.dev/officer/framework/secret"
)

// StreamWriter is the write half of a stream connection, satisfied by
// *websocket.Conn.
type StreamWriter interface {
	Write(ctx context.Context, typ websocket.MessageType, p []byte) error
}

// StreamRefusal preserves the HTTP status of a failed upgrade.
type StreamRefusal struct {
	Status int
	Err    error
}

func (e *StreamRefusal) Error() string { return e.Err.Error() }
func (e *StreamRefusal) Unwrap() error { return e.Err }

// DialStream opens url. Callers with a query token must redact dial errors.
// Redirects are refused as for REST so an authentication frame cannot reach
// a host a redirect chose.
func DialStream(ctx context.Context, vendor, url string) (*websocket.Conn, error) {
	return DialObservedStream(ctx, vendor, url, nil)
}

// DialObservedStream also signals received ping and pong frames. The
// callback runs on the reader and must not block.
func DialObservedStream(ctx context.Context, vendor, url string, activity func()) (*websocket.Conn, error) {
	opts := &websocket.DialOptions{HTTPClient: &http.Client{CheckRedirect: RefuseRedirect}}
	if activity != nil {
		opts.OnPingReceived = func(context.Context, []byte) bool { activity(); return true }
		opts.OnPongReceived = func(context.Context, []byte) { activity() }
	}
	conn, resp, err := websocket.Dial(ctx, url, opts)
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			err = &StreamRefusal{Status: resp.StatusCode, Err: err}
		}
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

// ErrorBodyLimit bounds untrusted error details independently of the size of
// successful account, order and instrument responses.
const ErrorBodyLimit = 64 << 10

// ErrTruncated identifies a response too large to safely decode as a refusal.
var ErrTruncated = errors.New("HTTP error body truncated")

// ReadResponse reads an ordinary REST response. A truncated prefix must
// never be interpreted as a complete venue rejection or printed in a log.
func ReadResponse(status int, body io.Reader) ([]byte, error) {
	if status >= 200 && status < 300 {
		return io.ReadAll(body)
	}
	data, err := io.ReadAll(io.LimitReader(body, ErrorBodyLimit+1))
	if len(data) > ErrorBodyLimit {
		return nil, ErrTruncated
	}
	return data, err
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
	match   func(error) bool
}

func (e *requestError) Error() string        { return e.message }
func (e *requestError) Unwrap() error        { return e.cause }
func (e *requestError) Is(target error) bool { return e.match != nil && e.match(target) }

// Wrap preserves errors.Is and the dial classification without exposing the
// original URL, addresses or inner transport error through Unwrap or As.
// The caller must supply its connection's non-nil credential redactor.
func Wrap(redactor *secret.Redactor, vendor, operation string, err error) error {
	var op *net.OpError
	var cause error
	if errors.As(err, &op) && op.Err != nil {
		cause = &net.OpError{
			Op: redactor.Replace(op.Op), Net: redactor.Replace(op.Net),
			Err: errors.New(redactor.Replace(op.Err.Error())),
		}
	} else {
		// JSON decoder errors are leaves. Preserve their classification
		// without carrying text from a rejected field through the chain.
		switch e := err.(type) {
		case *json.SyntaxError:
			if redactor.Replace(e.Error()) == e.Error() {
				copy := *e
				cause = &copy
			}
		case *json.UnmarshalTypeError:
			copy := *e
			copy.Value = redactor.Replace(copy.Value)
			copy.Field = redactor.Replace(copy.Field)
			copy.Struct = redactor.Replace(copy.Struct)
			cause = &copy
		}
	}
	return &requestError{
		cause:   cause,
		message: redactor.Replace(vendor + ": " + operation + ": " + err.Error()),
		match:   func(target error) bool { return errors.Is(err, target) },
	}
}

// ErrorMessage bounds a fully redacted upstream error detail.
func ErrorMessage(message string) string {
	if len(message) > ErrorBodyLimit {
		return ErrTruncated.Error()
	}
	return message
}

// NewRequestError retains an already redacted message and a caller-chosen cause.
func NewRequestError(message string, cause error) error {
	return &requestError{message: message, cause: cause}
}
