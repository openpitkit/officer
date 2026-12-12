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

// Package bitget implements the Classic Spot v2 protocol.
package bitget

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/internal/apikey"
	"go.openpit.dev/officer/internal/vendorhttp"
)

const (
	REST          = "https://api.bitget.com"
	PublicStream  = "wss://ws.bitget.com/v2/ws/public"
	PrivateStream = "wss://ws.bitget.com/v2/ws/private"
	DemoStream    = "wss://wspap.bitget.com/v2/ws/private"
)

type Client struct {
	base string
	http *http.Client
	keys apikey.PassphraseCredentials
	demo bool
}

func NewClient(base, raw string, demo bool) (*Client, error) {
	keys, _, err := apikey.ParseWithPassphrase(raw, "Bitget")
	if err != nil {
		return nil, domain.WithValidationPointer("/credentials"+domain.ValidationPointer(err), err)
	}
	return &Client{base: base, http: vendorhttp.CopyClient(&http.Client{Timeout: 10 * time.Second}), keys: keys, demo: demo}, nil
}

type Refusal string

func (e Refusal) Error() string { return "Bitget refused request (" + string(e) + ")" }

func timestamp() string { return strconv.FormatInt(time.Now().UnixMilli(), 10) }

func (c *Client) Signed(ctx context.Context, method, path string, body, result any) error {
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return errors.New("bitget: cannot encode request")
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(data))
	if err != nil {
		return errors.New("bitget: invalid request")
	}
	ts := timestamp()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("ACCESS-KEY", c.keys.APIKey)
	req.Header.Set("ACCESS-PASSPHRASE", c.keys.Passphrase)
	req.Header.Set("ACCESS-TIMESTAMP", ts)
	req.Header.Set("ACCESS-SIGN", vendorhttp.SignBase64(ts+method+req.URL.RequestURI()+string(data), c.keys.APISecret))
	if c.demo {
		req.Header.Set("paptrading", "1")
	}
	return read(c.http, req, result)
}

func read(client *http.Client, req *http.Request, result any) error {
	var envelope struct {
		Code string          `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	status, err := vendorhttp.ReadEnvelope(client, req, &envelope)
	if status == http.StatusTooManyRequests {
		return Refusal("429")
	}
	if err != nil {
		return fmt.Errorf("bitget: %w", err)
	}
	if envelope.Code == "429" {
		return Refusal("429")
	}
	if len(envelope.Code) != 5 || strings.Trim(envelope.Code, "0123456789") != "" {
		return errors.New("bitget: invalid response code")
	}
	if envelope.Code != "00000" {
		return Refusal(envelope.Code)
	}
	if status != http.StatusOK || string(envelope.Data) == "null" || json.Unmarshal(envelope.Data, result) != nil {
		return errors.New("bitget: invalid response data")
	}
	return nil
}

type Instrument struct {
	Symbol            string `json:"symbol"`
	Base              string `json:"baseCoin"`
	Quote             string `json:"quoteCoin"`
	Status            string `json:"status"`
	PricePrecision    string `json:"pricePrecision"`
	QuantityPrecision string `json:"quantityPrecision"`
	MinimumUSDT       string `json:"minTradeUSDT"`
}

func Instruments(ctx context.Context, base string) ([]Instrument, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v2/spot/public/symbols", nil)
	if err != nil {
		return nil, err
	}
	var rows []Instrument
	if err := read(vendorhttp.CopyClient(&http.Client{Timeout: 10 * time.Second}), req, &rows); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(rows))
	for _, r := range rows {
		if r.Symbol == "" || r.Base == "" || r.Quote == "" || r.Status == "" || seen[r.Symbol] {
			return nil, errors.New("bitget: invalid instrument catalogue")
		}
		seen[r.Symbol] = true
	}
	return rows, nil
}

func (c *Client) Instruments(ctx context.Context) ([]Instrument, error) {
	return Instruments(ctx, c.base)
}

func (c *Client) Login(ctx context.Context, conn vendorhttp.StreamWriter) error {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	frame := struct {
		Operation string `json:"op"`
		Args      [1]struct {
			Key        string `json:"apiKey"`
			Passphrase string `json:"passphrase"`
			Time       string `json:"timestamp"`
			Signature  string `json:"sign"`
		} `json:"args"`
	}{Operation: "login"}
	auth := &frame.Args[0]
	auth.Key = c.keys.APIKey
	auth.Passphrase = c.keys.Passphrase
	auth.Time = ts
	auth.Signature = vendorhttp.SignBase64(ts+"GET/user/verify", c.keys.APISecret)
	data, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, data)
}

type Topic struct {
	Type    string `json:"instType"`
	Channel string `json:"channel"`
	Symbol  string `json:"instId"`
}

func Subscribe(ctx context.Context, conn vendorhttp.StreamWriter, channel string, symbols []string) error {
	args := make([]Topic, len(symbols))
	for i, s := range symbols {
		args[i] = Topic{Type: "SPOT", Channel: channel, Symbol: s}
	}
	raw, err := json.Marshal(struct {
		Op   string  `json:"op"`
		Args []Topic `json:"args"`
	}{"subscribe", args})
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, raw)
}

type OrderResponse struct {
	OrderID  string `json:"orderId"`
	ClientID string `json:"clientOid"`
}

func (c *Client) Get(ctx context.Context, path string, query url.Values, out any) error {
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return c.Signed(ctx, http.MethodGet, path, nil, out)
}
