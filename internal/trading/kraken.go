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
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/shopspring/decimal"
	"go.openpit.dev/officer/framework/domain"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/officer/internal/kraken"
)

type krakenSpot struct{ client *kraken.Client }

func NewKrakenConnector(connection domain.TradingConnection) (fwtrading.Connector, error) {
	if connection.Mode != domain.TradingModeLive {
		return nil, domain.NewValidationError("/mode", "enum", "Kraken supports live spot trading only")
	}
	client, err := kraken.NewClient(kraken.REST, connection.Credentials)
	if err != nil {
		return nil, err
	}
	return newRemoteSpot("Kraken", kraken.PrivateStream, connection, &krakenSpot{client})
}

func (k *krakenSpot) account(ctx context.Context) (string, error) {
	var info struct {
		Account string `json:"iban"`
	}
	err := k.client.Private(ctx, "GetApiKeyInfo", nil, &info)
	return info.Account, err
}

func (k *krakenSpot) catalogue(ctx context.Context) (map[string]remotePair, error) {
	rows, err := k.client.Pairs(ctx)
	if err != nil {
		return nil, err
	}
	pairs := make(map[string]remotePair, len(rows))
	for key, r := range rows {
		if key == "" || r.Base == "" || r.Quote == "" {
			return nil, errors.New("kraken: missing pair asset codes")
		}
		base, quote, ok := strings.Cut(r.WSName, "/")
		if !ok || base == "" || quote == "" || r.AltName == "" || strings.Contains(quote, "/") || strings.HasSuffix(r.AltName, ".d") {
			continue
		}
		name := kraken.Asset(base) + "/" + kraken.Asset(quote)
		if _, duplicate := pairs[name]; duplicate {
			return nil, errors.New("kraken: ambiguous pair")
		}
		p := remotePair{key: key, baseCode: r.Base, quoteCode: r.Quote, name: r.AltName, base: kraken.Asset(base), quote: kraken.Asset(quote), minQty: r.Min, minCost: r.MinCost, tick: r.Tick, active: r.Status == "online"}
		if r.LotDecimals != nil {
			p.lotDigits = strconv.Itoa(*r.LotDecimals)
		}
		pairs[name] = p
	}
	return pairs, nil
}

func (*krakenSpot) route(order fwtrading.Order) (string, error) {
	tif, err := parseSpotRoute(order.Route, "Kraken", order.LimitPrice != "")
	if err != nil {
		return "", err
	}
	if tif == "FOK" {
		return "", fmt.Errorf("%w: Kraken limit orders require GTC or IOC", fwtrading.ErrUnsupported)
	}
	return tif, nil
}

func (k *krakenSpot) place(ctx context.Context, order fwtrading.Order, pair remotePair, clientID, tif string) (string, error) {
	fields := url.Values{"type": {string(order.Side)}, "pair": {pair.name}, "volume": {order.Quantity}, "cl_ord_id": {clientID}, "oflags": {"fciq"}}
	if order.LimitPrice == "" {
		fields.Set("ordertype", "market")
	} else {
		fields.Set("ordertype", "limit")
		fields.Set("price", order.LimitPrice)
		fields.Set("timeinforce", tif)
	}
	var ack struct {
		IDs []string `json:"txid"`
	}
	if err := k.client.Private(ctx, "AddOrder", fields, &ack); err != nil {
		var refusal kraken.Refusal
		if errors.As(err, &refusal) {
			return "", fmt.Errorf("%w: %s", fwtrading.ErrRejected, refusal.Error())
		}
		return "", err
	}
	if len(ack.IDs) != 1 {
		return "", errors.New("kraken: expected one spot order")
	}
	return ack.IDs[0], nil
}

type krakenOrder struct {
	Client      string   `json:"cl_ord_id"`
	Status      string   `json:"status"`
	Volume      string   `json:"vol"`
	Executed    string   `json:"vol_exec"`
	Trades      []string `json:"trades"`
	Description struct {
		Pair string           `json:"pair"`
		Type domain.OrderSide `json:"type"`
	} `json:"descr"`
}

func krakenClientID(value string) string {
	if len(value) == 36 && value[8] == '-' && value[13] == '-' && value[18] == '-' && value[23] == '-' {
		return strings.ReplaceAll(value, "-", "")
	}
	return value
}

func (k *krakenSpot) resolve(ctx context.Context, clientID string, _ time.Time) (string, error) {
	params := url.Values{"cl_ord_id": {clientID}}
	var live struct {
		Open map[string]krakenOrder `json:"open"`
	}
	if err := k.client.Private(ctx, "OpenOrders", params, &live); err != nil {
		return "", err
	}
	if live.Open == nil {
		return "", errors.New("kraken: incomplete or ambiguous open orders")
	}
	for id, row := range live.Open {
		if krakenClientID(row.Client) == clientID {
			return id, nil
		}
	}
	var settled struct {
		Closed map[string]krakenOrder `json:"closed"`
		Count  int                    `json:"count"`
	}
	if err := k.client.Private(ctx, "ClosedOrders", params, &settled); err != nil {
		return "", err
	}
	if settled.Closed == nil {
		return "", errors.New("kraken: incomplete or ambiguous closed orders")
	}
	for id, row := range settled.Closed {
		if krakenClientID(row.Client) == clientID {
			return id, nil
		}
	}
	if len(live.Open) != 0 || len(settled.Closed) != 0 || settled.Count > 0 {
		return "", errors.New("kraken: order identity mismatch")
	}
	return "", errSpotOrderAbsent
}

func (k *krakenSpot) history(ctx context.Context, ref fwtrading.OrderRef, pair remotePair, clientID string) (fwtrading.Snapshot, error) {
	id := ref.VenueOrderID
	if id == "" {
		found, err := k.resolve(ctx, clientID, ref.CreatedAt)
		if err != nil {
			return fwtrading.Snapshot{}, err
		}
		id = found
	}
	var rows map[string]krakenOrder
	if err := k.client.Private(ctx, "QueryOrders", url.Values{"txid": {id}, "trades": {"true"}}, &rows); err != nil {
		return fwtrading.Snapshot{}, err
	}
	order, ok := rows[id]
	if !ok || len(rows) != 1 || krakenClientID(order.Client) != clientID || (order.Description.Pair != pair.name && order.Description.Pair != pair.key) || order.Description.Type != ref.Side {
		return fwtrading.Snapshot{}, errors.New("kraken: order identity mismatch")
	}
	var status fwtrading.VenueStatus
	switch order.Status {
	case "pending", "open":
		status = fwtrading.VenueStatusOpen
	case "closed":
		status = fwtrading.VenueStatusFilled
	case "canceled", "expired":
		status = fwtrading.VenueStatusCancelled
	default:
		return fwtrading.Snapshot{}, errors.New("kraken: unknown order status")
	}
	trades, err := k.trades(ctx, id, order, pair)
	if err != nil {
		return fwtrading.Snapshot{}, err
	}
	return spotSnapshot(id, status, order.Volume, order.Executed, trades, pair)
}

type krakenTrade struct {
	Order   string           `json:"ordertxid"`
	Pair    string           `json:"pair"`
	Type    domain.OrderSide `json:"type"`
	At      json.Number      `json:"time"`
	Volume  string           `json:"vol"`
	Price   string           `json:"price"`
	Ledgers []string         `json:"ledgers"`
}

func (k *krakenSpot) trades(ctx context.Context, id string, order krakenOrder, pair remotePair) ([]spotTrade, error) {
	var result []spotTrade
	tradeRows := make(map[string]krakenTrade)
	var ledgerIDs []string
	for start := 0; start < len(order.Trades); start += 20 {
		ids := order.Trades[start:min(start+20, len(order.Trades))]
		var rows map[string]krakenTrade
		if err := k.client.Private(ctx, "QueryTrades", url.Values{"txid": {strings.Join(ids, ",")}, "ledgers": {"true"}}, &rows); err != nil {
			return nil, err
		}
		for _, tradeID := range ids {
			row, found := rows[tradeID]
			at, err := domain.ParseEngineDecimal(row.At.String())
			if !found || row.Order != id || (row.Pair != pair.name && row.Pair != pair.key) || row.Type != order.Description.Type || err != nil || !at.IsPositive() || !at.LessThan(decimal.NewFromInt(253402300800)) || !at.Equal(at.Truncate(9)) {
				return nil, errors.New("kraken: inconsistent execution")
			}
			seconds := at.IntPart()
			instant := time.Unix(seconds, at.Sub(at.Truncate(0)).Shift(9).IntPart()).UTC()
			if _, exists := tradeRows[tradeID]; exists || len(row.Ledgers) == 0 {
				return nil, errors.New("kraken: duplicate trade or missing trade ledgers")
			}
			tradeRows[tradeID] = row
			ledgerIDs = append(ledgerIDs, row.Ledgers...)
			result = append(result, spotTrade{id: tradeID, quantity: row.Volume, price: row.Price, at: instant})
		}
	}
	ledgers := make(map[string]krakenLedger, len(ledgerIDs))
	for start := 0; start < len(ledgerIDs); start += 20 {
		batch := ledgerIDs[start:min(start+20, len(ledgerIDs))]
		var rows map[string]krakenLedger
		if err := k.client.Private(ctx, "QueryLedgers", url.Values{"id": {strings.Join(batch, ",")}}, &rows); err != nil {
			return nil, err
		}
		for _, id := range batch {
			row, found := rows[id]
			if _, duplicate := ledgers[id]; !found || id == "" || duplicate {
				return nil, errors.New("kraken: missing or duplicate trade ledger")
			}
			ledgers[id] = row
		}
	}
	for i := range result {
		fee, currency, err := k.commission(ctx, tradeRows[result[i].id].Ledgers, ledgers, pair)
		if err != nil {
			return nil, err
		}
		result[i].fee, result[i].currency = fee, currency
	}
	slices.SortFunc(result, func(a, b spotTrade) int {
		if n := a.at.Compare(b.at); n != 0 {
			return n
		}
		return strings.Compare(a.id, b.id)
	})
	return result, nil
}

type krakenLedger struct {
	Asset string `json:"asset"`
	Fee   string `json:"fee"`
}

func (k *krakenSpot) commission(ctx context.Context, ids []string, ledgers map[string]krakenLedger, pair remotePair) (string, string, error) {
	total := decimal.Zero
	asset := ""
	for _, id := range ids {
		row := ledgers[id]
		fee, err := domain.ParseEngineDecimal(row.Fee)
		if err != nil {
			return "", "", errors.New("kraken: invalid trade ledger")
		}
		if fee.IsZero() {
			continue
		}
		if row.Asset == "" || (asset != "" && asset != row.Asset) {
			return "", "", errors.New("kraken: fees in multiple or missing assets")
		}
		asset = row.Asset
		total = total.Add(fee)
	}
	if asset == "" {
		return "0", "", nil
	}
	switch asset {
	case pair.baseCode:
		return total.String(), pair.base, nil
	case pair.quoteCode:
		return total.String(), pair.quote, nil
	}
	assets, err := k.client.Assets(ctx)
	if err != nil {
		return "", "", err
	}
	name, ok := assets[asset]
	if !ok || name == "" {
		return "", "", errors.New("kraken: unknown commission asset")
	}
	return total.String(), kraken.Asset(name), nil
}

type krakenFrame struct {
	Channel string `json:"channel"`
	Method  string `json:"method"`
	Success bool   `json:"success"`
	Result  struct {
		Channel string `json:"channel"`
	} `json:"result"`
	Data []struct {
		Client string          `json:"cl_ord_id"`
		Order  string          `json:"order_id"`
		Status json.RawMessage `json:"order_status"`
		Filled json.RawMessage `json:"cum_qty"`
	} `json:"data"`
}

func (k *krakenSpot) activate(ctx context.Context, conn *websocket.Conn) error {
	if err := k.client.Subscribe(ctx, conn); err != nil {
		return err
	}
	for {
		var frame krakenFrame
		if err := readSpotFrame(ctx, conn, &frame); err != nil {
			return err
		}
		if frame.Channel == "status" || frame.Channel == "heartbeat" {
			continue
		}
		if frame.Method != "subscribe" || !frame.Success || frame.Result.Channel != "executions" {
			return errSpotSubscription
		}
		return nil
	}
}
func (*krakenSpot) ping() string { return `{"method":"ping"}` }
func (*krakenSpot) pong(raw []byte) bool {
	var msg struct {
		Method string `json:"method"`
	}
	return json.Unmarshal(raw, &msg) == nil && msg.Method == "pong"
}
func (*krakenSpot) updates(raw []byte, orders map[string]string) ([]spotUpdate, error) {
	var msg krakenFrame
	if json.Unmarshal(raw, &msg) != nil {
		return nil, errors.New("kraken: invalid frame")
	}
	if msg.Channel == "status" || msg.Channel == "heartbeat" {
		return nil, nil
	}
	if msg.Channel != "executions" || msg.Data == nil {
		return nil, errors.New("kraken: invalid execution stream")
	}
	var refs []spotUpdate
	resolved := make(map[string]string)
	for clientID, venueID := range orders {
		if venueID != "" {
			resolved[venueID] = clientID
		}
	}
	identified := make(map[string]bool)
	for _, row := range msg.Data {
		if id, own := spotOfficerID(krakenClientID(row.Client)); own && row.Order != "" {
			resolved[row.Order] = id
			identified[id] = true
		}
	}
	for _, row := range msg.Data {
		var lookups []spotUpdate
		id, own := spotOfficerID(krakenClientID(row.Client))
		if row.Client != "" && !own {
			continue
		}
		if row.Client == "" {
			id = resolved[row.Order]
			if id == "" {
				pending := false
				for clientID, venueID := range orders {
					if venueID == "" && !identified[clientID] {
						pending = true
						lookups = append(lookups, spotUpdate{ref: fwtrading.OrderRef{ClientOrderID: clientID}})
					}
				}
				if !pending {
					continue
				}
			}
		} else {
			resolved[row.Order] = id
		}
		if row.Order == "" {
			return nil, errors.New("kraken: missing order reference")
		}
		var status fwtrading.VenueStatus
		var state string
		if len(row.Status) != 0 {
			if json.Unmarshal(row.Status, &state) != nil || state == "" {
				return nil, errors.New("kraken: invalid stream order status")
			}
		}
		switch state {
		case "":
		case "pending_new", "new", "partially_filled":
			status = fwtrading.VenueStatusOpen
		case "filled":
			status = fwtrading.VenueStatusFilled
		case "canceled", "expired":
			status = fwtrading.VenueStatusCancelled
		default:
			return nil, errors.New("kraken: unknown stream order status")
		}
		var quantity json.Number
		if len(row.Filled) != 0 {
			if json.Unmarshal(row.Filled, &quantity) != nil {
				return nil, errors.New("kraken: invalid stream cumulative quantity")
			}
			if _, err := parsePlainDecimal(quantity.String(), false); err != nil {
				return nil, errors.New("kraken: invalid stream cumulative quantity")
			}
		}
		refs = append(refs, spotUpdate{ref: fwtrading.OrderRef{ClientOrderID: id, VenueOrderID: row.Order}, status: status, quantity: quantity.String()})
		refs = append(refs, lookups...)
	}
	return refs, nil
}
