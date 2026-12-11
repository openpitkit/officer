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

// Package kraken implements Spot REST and the authenticated v2 feed.
package kraken

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/secret"
	"go.openpit.dev/officer/internal/apikey"
	"go.openpit.dev/officer/internal/vendorhttp"
)

const (
	REST          = "https://api.kraken.com"
	PrivateStream = "wss://ws-auth.kraken.com/v2"
)

// Kraken requires increasing nonces in arrival order. Key validation, live
// trading and stream reauthentication may use different clients. Stripes
// bound memory without retaining the keys of deleted connections.
type sequence struct {
	mu   sync.Mutex
	last int64
}

var sequences [256]sequence

type Client struct {
	base, key string
	secret    []byte
	seq       *sequence
	http      *http.Client
	redactor  *secret.Redactor
}

func NewClient(base, raw string) (*Client, error) {
	keys, err := apikey.Parse(raw, "Kraken")
	if err != nil {
		return nil, domain.WithValidationPointer("/credentials"+domain.ValidationPointer(err), err)
	}
	_, redactor, err := secret.CredentialRedactor(raw)
	if err != nil {
		return nil, err
	}
	secret, err := base64.StdEncoding.Strict().DecodeString(keys.APISecret)
	if err != nil || len(secret) == 0 {
		return nil, domain.NewValidationError("/credentials/apiSecret", "format", "Kraken secret must be base64")
	}
	hash := sha256.Sum256([]byte(keys.APIKey))
	return &Client{base: base, key: keys.APIKey, secret: secret, seq: &sequences[hash[0]], http: vendorhttp.CopyClient(&http.Client{Timeout: 10 * time.Second}), redactor: redactor}, nil
}

func signature(secret []byte, path, nonce, body string) string {
	digest := sha256.Sum256([]byte(nonce + body))
	mac := hmac.New(sha512.New, secret)
	mac.Write([]byte(path))
	mac.Write(digest[:])
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

type Refusal string

func (e Refusal) Error() string { return "Kraken refused request (" + string(e) + ")" }

func (c *Client) read(req *http.Request, result any) error {
	var envelope struct {
		Errors []string        `json:"error"`
		Result json.RawMessage `json:"result"`
	}
	status, err := vendorhttp.ReadEnvelope(c.http, req, &envelope)
	if err != nil {
		return fmt.Errorf("kraken: %w", err)
	}
	if len(envelope.Errors) == 1 {
		code := envelope.Errors[0]
		refused := strings.HasPrefix(code, "EGeneral:Invalid arguments:") || strings.HasPrefix(code, "EAccount:Invalid permissions:")
		switch code {
		case "EAccount:Invalid permissions", "EAuth:Account temporary disabled", "EAuth:Account unconfirmed", "EAuth:Rate limit exceeded", "EAuth:Too many requests", "ETrade:Invalid request", "EBM:limit exceeded:CAL",
			"EOrder:Cannot open opposing position", "EOrder:Cannot open position", "EOrder:Margin allowance exceeded", "EOrder:Margin level too low", "EOrder:Margin position size exceeded", "EOrder:Insufficient margin", "EOrder:Positions limit exceeded", "EOrder:Scheduled orders limit exceeded", "EOrder:Unknown position", "EOrder:Reduce only:Non-PC", "EOrder:Reduce only:No position exists":
			refused = true
		case "EOrder:Rate limit exceeded", "EOrder:Orders limit exceeded", "EOrder:Domain rate limit exceeded", "EOrder:Tick size check failed", "EGeneral:Invalid arguments", "EGeneral:Temporary lockout", "EAPI:Rate limit exceeded", "EService:Market in cancel_only mode", "EService:Market in post_only mode", "EService:Market in limit_only mode", "EOrder:Insufficient funds", "EOrder:Order minimum not met", "EOrder:Cost minimum not met", "EOrder:Invalid price", "EOrder:Invalid volume", "EQuery:Unknown asset pair", "EAPI:Invalid key", "EAPI:Invalid signature", "EGeneral:Permission denied", "EAPI:Invalid nonce":
			refused = true
		}
		if refused {
			if requestSignature := req.Header.Get("API-Sign"); requestSignature != "" {
				code = strings.ReplaceAll(code, requestSignature, "[redacted]")
			}
			return Refusal(vendorhttp.ErrorMessage(c.redactor.Replace(code)))
		}
	}
	if envelope.Errors == nil || len(envelope.Errors) > 0 || status != http.StatusOK || string(envelope.Result) == "null" || json.Unmarshal(envelope.Result, result) != nil {
		return errors.New("kraken: unsuccessful or invalid response")
	}
	return nil
}

func (c *Client) Private(ctx context.Context, method string, fields url.Values, result any) error {
	c.seq.mu.Lock()
	defer c.seq.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	c.seq.last = max(c.seq.last+1, time.Now().UnixMilli())
	nonce := strconv.FormatInt(c.seq.last, 10)
	path := "/0/private/" + method
	body := "nonce=" + nonce
	if len(fields) != 0 {
		body += "&" + fields.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, strings.NewReader(body))
	if err != nil {
		return errors.New("kraken: invalid request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("API-Key", c.key)
	req.Header.Set("API-Sign", signature(c.secret, path, nonce, body))
	return c.read(req, result)
}

type Pair struct {
	Base        string `json:"base"`
	Quote       string `json:"quote"`
	AltName     string `json:"altname"`
	WSName      string `json:"wsname"`
	Status      string `json:"status"`
	Min         string `json:"ordermin"`
	MinCost     string `json:"costmin"`
	Tick        string `json:"tick_size"`
	LotDecimals *int   `json:"lot_decimals"`
}

func (c *Client) Pairs(ctx context.Context) (map[string]Pair, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/0/public/AssetPairs", nil)
	if err != nil {
		return nil, err
	}
	var rows map[string]Pair
	if err := c.read(req, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func (c *Client) Subscribe(ctx context.Context, conn vendorhttp.StreamWriter) error {
	var data struct {
		Token string `json:"token"`
	}
	if err := c.Private(ctx, "GetWebSocketsToken", nil, &data); err != nil {
		return err
	}
	if data.Token == "" {
		return errors.New("kraken: missing websocket token")
	}
	frame, err := json.Marshal(map[string]any{"method": "subscribe", "params": map[string]any{"channel": "executions", "token": data.Token, "snap_orders": true, "snap_trades": false}})
	if err != nil {
		return err
	}
	if conn.Write(ctx, websocket.MessageText, frame) != nil {
		return errors.New("kraken: execution subscription failed")
	}
	return nil
}

// Asset maps REST asset codes to the v2 trading symbol.
func Asset(asset string) string {
	asset = strings.ToUpper(strings.TrimSpace(asset))
	switch asset {
	case "XBT":
		return "BTC"
	case "XDG":
		return "DOGE"
	default:
		return asset
	}
}

// Assets returns catalogue asset codes and their alternate names.
func (c *Client) Assets(ctx context.Context) (map[string]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/0/public/Assets", nil)
	if err != nil {
		return nil, err
	}
	var rows map[string]struct {
		AltName string `json:"altname"`
	}
	if err := c.read(req, &rows); err != nil {
		return nil, err
	}
	result := make(map[string]string, len(rows))
	for id, row := range rows {
		result[id] = row.AltName
	}
	return result, nil
}
