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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"go.openpit.dev/officer/framework/domain"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/officer/internal/bitget"
)

// bitgetClientIDWindow is how long an order is found by its client ID: Bitget
// answers for two hours, less a margin for clock skew.
const bitgetClientIDWindow = 2*time.Hour - 5*time.Minute

type bitgetSpot struct{ client *bitget.Client }

func NewBitgetConnector(connection domain.TradingConnection) (fwtrading.Connector, error) {
	if !domain.TradingModeSupported(connection.Mode) {
		return nil, errors.New("bitget: unsupported trading mode")
	}
	demo := connection.Mode == domain.TradingModePaper
	stream := bitget.PrivateStream
	if demo {
		stream = bitget.DemoStream
	}
	client, err := bitget.NewClient(bitget.REST, connection.Credentials, demo)
	if err != nil {
		return nil, err
	}
	return newRemoteSpot("Bitget", stream, connection, &bitgetSpot{client})
}

func (b *bitgetSpot) account(ctx context.Context) (string, error) {
	var info struct {
		UserID string `json:"userId"`
	}
	if err := b.client.Get(ctx, "/api/v2/spot/account/info", nil, &info); err != nil {
		return "", err
	}
	var deduction struct {
		Deduct string `json:"deduct"`
	}
	if err := b.client.Get(ctx, "/api/v2/spot/account/deduct-info", nil, &deduction); err != nil {
		return "", err
	}
	if deduction.Deduct != "off" {
		return "", errors.New("bitget: BGB fee deduction must be off")
	}
	return info.UserID, nil
}

func (b *bitgetSpot) catalogue(ctx context.Context) (map[string]remotePair, error) {
	rows, err := b.client.Instruments(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]remotePair, len(rows))
	for _, row := range rows {
		p := remotePair{base: row.Base, quote: row.Quote, active: row.Status == "online", priceDigits: row.PricePrecision, lotDigits: row.QuantityPrecision}
		if row.Quote == "USDT" {
			p.minCost = row.MinimumUSDT
		}
		out[row.Symbol] = p
	}
	return out, nil
}

func (*bitgetSpot) route(order fwtrading.Order) (string, error) {
	if order.LimitPrice == "" && order.Side == domain.OrderSideBuy {
		return "", fmt.Errorf("%w: Bitget spot market buys take quote currency, use a limit buy for base quantity", fwtrading.ErrUnsupported)
	}
	tif, err := parseSpotRoute(order.Route, "Bitget", order.LimitPrice != "")
	return strings.ToLower(tif), err
}

func (b *bitgetSpot) place(ctx context.Context, order fwtrading.Order, _ remotePair, clientID, tif string) (string, error) {
	fields := map[string]string{"symbol": order.Symbol, "clientOid": clientID, "side": string(order.Side), "size": order.Quantity}
	if order.LimitPrice == "" {
		fields["orderType"] = "market"
		fields["force"] = "gtc"
	} else {
		fields["orderType"] = "limit"
		fields["price"] = order.LimitPrice
		fields["force"] = tif
	}
	var ack bitget.OrderResponse
	if err := b.client.Signed(ctx, http.MethodPost, "/api/v2/spot/trade/place-order", fields, &ack); err != nil {
		var refusal bitget.Refusal
		if errors.As(err, &refusal) {
			switch refusal {
			case "40013", "40022", "40024", "40026", "40034", "40053", "40057", "40059", "40078", "40100", "40101", "43128", "45035", "45043", "43008", "43011", "43012", "40762", "43005", "43006", "43007", "43009", "43010", "43027", "45110", "45111", "45112", "45113", "45114", "45115", "40009", "40012", "40014", "40018", "40037", "429", "40001", "40002", "40003", "40005", "40006", "40007", "40008", "40011", "40017", "40019", "40020", "40023", "40025", "40036", "40038", "40040", "40041", "40064", "40102", "42016", "43028", "43037", "43038", "43039", "43040", "43041", "43042":
				return "", fmt.Errorf("%w: %s", fwtrading.ErrRejected, refusal.Error())
			}
		}
		return "", err
	}
	if ack.ClientID != clientID || !isDecimalID(ack.OrderID) {
		return "", errors.New("bitget: invalid order acknowledgement")
	}
	return ack.OrderID, nil
}

type bitgetOrder struct {
	bitget.OrderResponse
	Symbol string           `json:"symbol"`
	Side   domain.OrderSide `json:"side"`
	Status string           `json:"status"`
	Size   string           `json:"size"`
	Filled string           `json:"baseVolume"`
}

type bitgetFill struct {
	ID     string           `json:"tradeId"`
	Order  string           `json:"orderId"`
	Symbol string           `json:"symbol"`
	Side   domain.OrderSide `json:"side"`
	Size   string           `json:"size"`
	Price  string           `json:"priceAvg"`
	At     string           `json:"cTime"`
	Fee    struct {
		Deduction string `json:"deduction"`
		Currency  string `json:"feeCoin"`
		Total     string `json:"totalFee"`
	} `json:"feeDetail"`
}

func (b *bitgetSpot) history(ctx context.Context, ref fwtrading.OrderRef, pair remotePair, clientID string) (fwtrading.Snapshot, error) {
	q := url.Values{}
	if ref.VenueOrderID == "" {
		q.Set("clientOid", clientID)
	} else {
		q.Set("orderId", ref.VenueOrderID)
	}
	var orders []bitgetOrder
	err := b.client.Get(ctx, "/api/v2/spot/trade/orderInfo", q, &orders)
	var refusal bitget.Refusal
	missing := errors.As(err, &refusal) && refusal == "43001" || err == nil && orders != nil && len(orders) == 0
	if missing && ref.VenueOrderID == "" {
		if age := time.Since(ref.CreatedAt); ref.CreatedAt.IsZero() || age < 0 || age >= bitgetClientIDWindow {
			return fwtrading.Snapshot{}, errors.New("bitget: venue no longer answers reliably by client ID")
		}
		return fwtrading.Snapshot{}, errSpotOrderAbsent
	}
	if err != nil {
		return fwtrading.Snapshot{}, err
	}
	if len(orders) != 1 {
		return fwtrading.Snapshot{}, errors.New("bitget: order not uniquely confirmed")
	}
	order := orders[0]
	if !isDecimalID(order.OrderID) || order.ClientID != clientID || ref.Symbol != order.Symbol || ref.Side != order.Side || (ref.VenueOrderID != "" && ref.VenueOrderID != order.OrderID) {
		return fwtrading.Snapshot{}, errors.New("bitget: wrong order returned")
	}
	var status fwtrading.VenueStatus
	switch order.Status {
	case "live", "partially_filled":
		status = fwtrading.VenueStatusOpen
	case "filled":
		status = fwtrading.VenueStatusFilled
	case "cancelled":
		status = fwtrading.VenueStatusCancelled
	default:
		return fwtrading.Snapshot{}, errors.New("bitget: unknown order status")
	}
	total, err := parsePlainDecimal(order.Filled, false)
	if err != nil {
		return fwtrading.Snapshot{}, errors.New("bitget: invalid filled quantity")
	}
	var trades []spotTrade
	if !total.IsZero() {
		trades, err = b.trades(ctx, order)
		if err != nil {
			return fwtrading.Snapshot{}, err
		}
	}
	return spotSnapshot(order.OrderID, status, order.Size, order.Filled, trades, pair)
}

func (b *bitgetSpot) trades(ctx context.Context, order bitgetOrder) ([]spotTrade, error) {
	q := url.Values{"orderId": {order.OrderID}, "symbol": {order.Symbol}, "limit": {"100"}}
	var trades []spotTrade
	last := ""
	for {
		var rows []bitgetFill
		if err := b.client.Get(ctx, "/api/v2/spot/trade/fills", q, &rows); err != nil {
			return nil, err
		}
		for _, row := range rows {
			at, err := strconv.ParseInt(row.At, 10, 64)
			if err != nil || at <= 0 || at > 253402300799999 || row.Order != order.OrderID || row.Symbol != order.Symbol || row.Side != order.Side || !isDecimalID(row.ID) ||
				(last != "" && (len(last) < len(row.ID) || (len(last) == len(row.ID) && last <= row.ID))) {
				return nil, errors.New("bitget: disconnected execution history")
			}
			if row.Fee.Deduction != "no" {
				return nil, errors.New("bitget: fill requires BGB fee deduction off")
			}
			fee, err := domain.ParseEngineDecimal(row.Fee.Total)
			if err != nil {
				return nil, errors.New("bitget: unreadable fill fee")
			}
			trades = append(trades, spotTrade{id: row.ID, quantity: row.Size, price: row.Price, fee: fee.Neg().String(), currency: row.Fee.Currency, at: time.UnixMilli(at).UTC()})
			last = row.ID
		}
		if len(rows) < 100 {
			break
		}
		q.Set("idLessThan", last)
	}
	slices.Reverse(trades)
	return trades, nil
}

type bitgetFrame struct {
	Event  string       `json:"event"`
	Code   json.Number  `json:"code"`
	Topic  bitget.Topic `json:"arg"`
	Action string       `json:"action"`
	Data   []struct {
		bitget.OrderResponse
		Status string `json:"status"`
		Filled string `json:"accBaseVolume"`
	} `json:"data"`
}

func (b *bitgetSpot) activate(ctx context.Context, conn *websocket.Conn) error {
	if _, err := b.account(ctx); err != nil {
		return err
	}
	if err := b.client.Login(ctx, conn); err != nil {
		return errors.New("bitget: login write failed")
	}
	var auth bitgetFrame
	if err := readSpotFrame(ctx, conn, &auth); err != nil {
		return err
	}
	if auth.Event != "login" || auth.Code.String() != "0" {
		return errSpotSubscription
	}
	if err := bitget.Subscribe(ctx, conn, "orders", []string{"default"}); err != nil {
		return err
	}
	var sub bitgetFrame
	if err := readSpotFrame(ctx, conn, &sub); err != nil {
		return err
	}
	if sub.Event != "subscribe" || sub.Topic.Channel != "orders" || sub.Topic.Type != "SPOT" || sub.Topic.Symbol != "default" {
		return errSpotSubscription
	}
	return nil
}
func (*bitgetSpot) ping() string         { return "ping" }
func (*bitgetSpot) pong(raw []byte) bool { return string(raw) == "pong" }
func (*bitgetSpot) updates(raw []byte, _ map[string]string) ([]spotUpdate, error) {
	var msg bitgetFrame
	if json.Unmarshal(raw, &msg) != nil || msg.Topic.Type != "SPOT" || msg.Topic.Channel != "orders" ||
		(msg.Action != "snapshot" && msg.Action != "update") || msg.Data == nil {
		return nil, errors.New("bitget: invalid order frame")
	}
	var refs []spotUpdate
	for _, update := range msg.Data {
		id, own := spotOfficerID(update.ClientID)
		if !own {
			continue
		}
		if !isDecimalID(update.OrderID) {
			return nil, errors.New("bitget: missing order id")
		}
		status := fwtrading.VenueStatusOpen
		switch update.Status {
		case "live", "partially_filled":
		case "filled":
			status = fwtrading.VenueStatusFilled
		case "cancelled":
			status = fwtrading.VenueStatusCancelled
		default:
			return nil, errors.New("bitget: unknown stream order status")
		}
		if _, err := parsePlainDecimal(update.Filled, false); err != nil {
			return nil, errors.New("bitget: invalid stream cumulative quantity")
		}
		refs = append(refs, spotUpdate{ref: fwtrading.OrderRef{ClientOrderID: id, VenueOrderID: update.OrderID}, status: status, quantity: update.Filled})
	}
	return refs, nil
}
