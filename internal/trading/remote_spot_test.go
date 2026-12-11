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
	"fmt"
	"github.com/coder/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/health"
	fwtrading "go.openpit.dev/officer/framework/trading"
)

func TestSpotSnapshotRequiresCompleteHistory(t *testing.T) {
	pair := remotePair{base: "BTC", quote: "USD"}
	first := spotTrade{id: "1", price: "100", quantity: "0.25", fee: "0.10", currency: "USD", at: time.Unix(1, 0)}
	last := spotTrade{id: "2", price: "101", quantity: "0.75", fee: "0", at: time.Unix(2, 0)}
	for _, status := range []fwtrading.VenueStatus{fwtrading.VenueStatusOpen, fwtrading.VenueStatusCancelled} {
		partial, err := spotSnapshot("order", status, "1", "0.25", []spotTrade{first}, pair)
		if err != nil || len(partial.Fills) != 1 || partial.Fills[0].Final || partial.Fills[0].Commission.Amount != "0.1" || partial.Fills[0].LeavesQuantity != "0.75" {
			t.Fatalf("partial: %+v %v", partial, err)
		}
	}
	filled, err := spotSnapshot("order", fwtrading.VenueStatusFilled, "1", "1", []spotTrade{first, last}, pair)
	if err != nil || len(filled.Fills) != 2 || filled.Fills[0].Final || !filled.Fills[1].Final || filled.Fills[1].CumQuantity != "1" || filled.Fills[1].VenueTradeID != "2" {
		t.Fatalf("filled: %+v %v", filled, err)
	}
	for _, change := range []string{"missing", "repeated", "excess", "commission", "currency", "quantity", "price", "id", "time"} {
		trades := []spotTrade{first, last}
		switch change {
		case "missing":
			trades = trades[:1]
		case "repeated":
			trades[1].id = "1"
		case "excess":
			trades[1].quantity = "1"
		case "commission":
			trades[1].fee = ""
		case "currency":
			trades[0].currency = ""
		case "quantity":
			trades[0].quantity = "-1"
		case "price":
			trades[0].price = "0"
		case "id":
			trades[1].id = ""
		case "time":
			trades[1].at = time.Time{}
		}
		if _, err := spotSnapshot("order", fwtrading.VenueStatusFilled, "1", "1", trades, pair); err == nil {
			t.Errorf("%s accepted", change)
		}
	}
}

func TestSpotProviderRestrictions(t *testing.T) {
	if _, err := NewKrakenConnector(domain.TradingConnection{Mode: domain.TradingModePaper}); err == nil {
		t.Error("Kraken cannot trade in paper mode")
	}
	if _, err := (&bitgetSpot{}).route(fwtrading.Order{Side: domain.OrderSideBuy}); err == nil {
		t.Error("Bitget buy would change quantity to quote budget")
	}
	if _, err := (&krakenSpot{}).route(fwtrading.Order{Side: domain.OrderSideBuy, LimitPrice: "1", Route: `{"timeInForce":"FOK"}`}); err == nil {
		t.Error("Kraken does not support FOK")
	}
}

type lagSpotWire struct {
	spotWire
	snapshot fwtrading.Snapshot
}

func (w *lagSpotWire) history(context.Context, fwtrading.OrderRef, remotePair, string) (fwtrading.Snapshot, error) {
	return w.snapshot, nil
}
func (w *lagSpotWire) catalogue(context.Context) (map[string]remotePair, error) {
	return map[string]remotePair{"BTCUSD": {base: "BTC", quote: "USD"}}, nil
}
func TestRemoteSpotRejectsLaggingHistory(t *testing.T) {
	external, err := domain.NewExternalID()
	if err != nil {
		t.Fatal(err)
	}
	id := external.String()
	wire := &lagSpotWire{snapshot: fwtrading.Snapshot{Status: fwtrading.VenueStatusOpen, FilledQuantity: "0"}}
	for _, status := range []fwtrading.VenueStatus{fwtrading.VenueStatusOpen, fwtrading.VenueStatusFilled, fwtrading.VenueStatusCancelled} {
		c := &remoteSpot{wire: wire, progress: map[string]spotUpdate{id: {status: status, quantity: "0.5"}}}
		ref := fwtrading.OrderRef{ClientOrderID: id, Symbol: "BTCUSD"}
		if _, _, err := c.Lookup(t.Context(), ref); err == nil {
			t.Fatal("accepted lagging quantity")
		}
		wire.snapshot.FilledQuantity = "0.5"
		if status != fwtrading.VenueStatusOpen {
			if _, _, err := c.Lookup(t.Context(), ref); err == nil {
				t.Fatal("accepted lagging status")
			}
		}
		wire.snapshot.Status = status
		if _, _, err := c.Lookup(t.Context(), ref); err != nil {
			t.Fatal(err)
		}
		if len(c.progress) != 0 {
			t.Fatal("caught-up progress retained")
		}
		wire.snapshot.Status = fwtrading.VenueStatusOpen
		wire.snapshot.FilledQuantity = "0"
	}
}

func TestKrakenStreamOptionalProgress(t *testing.T) {
	id, err := domain.NewExternalID()
	if err != nil {
		t.Fatal(err)
	}
	client, err := spotClientID(id.String())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		fields   string
		fail     bool
		status   fwtrading.VenueStatus
		quantity string
	}{
		{``, false, "", ""},
		{`,"order_status":"pending_new"`, false, fwtrading.VenueStatusOpen, ""},
		{`,"order_status":"new"`, false, fwtrading.VenueStatusOpen, ""},
		{`,"cum_qty":0.5`, false, "", "0.5"},
		{`,"order_status":"filled"`, false, fwtrading.VenueStatusFilled, ""},
		{`,"order_status":"canceled"`, false, fwtrading.VenueStatusCancelled, ""},
		{`,"order_status":"unknown"`, true, "", ""},
		{`,"order_status":""`, true, "", ""},
		{`,"order_status":null`, true, "", ""},
		{`,"order_status":7`, true, "", ""},
		{`,"cum_qty":null`, true, "", ""},
		{`,"cum_qty":""`, true, "", ""},
		{`,"cum_qty":"bad"`, true, "", ""},
		{`,"cum_qty":-1`, true, "", ""},
	} {
		t.Run(tc.fields, func(t *testing.T) {
			raw := fmt.Sprintf(`{"channel":"executions","data":[{"cl_ord_id":%q,"order_id":"123"%s}]}`, client, tc.fields)
			updates, err := (&krakenSpot{}).updates([]byte(raw))
			if (err != nil) != tc.fail {
				t.Fatalf("updates: %+v, %v", updates, err)
			}
			if !tc.fail && (len(updates) != 1 || updates[0].status != tc.status || updates[0].quantity != tc.quantity) {
				t.Fatalf("updates: %+v", updates)
			}
		})
	}
	raw := fmt.Sprintf(`{"action":"update","arg":{"instType":"SPOT","channel":"orders"},"data":[{"clientOid":%q,"orderId":"123","status":"live"}]}`, client)
	if _, err := (&bitgetSpot{}).updates([]byte(raw)); err == nil {
		t.Fatal("accepted missing Bitget cumulative quantity")
	}
}

type progressStreamWire struct{ spotWire }

func (*progressStreamWire) activate(context.Context, *websocket.Conn) error { return nil }

func TestRemoteSpotProgressCapacityAndMissingFields(t *testing.T) {
	ids := make([]string, 4)
	for i := range ids {
		id, err := domain.NewExternalID()
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id.String()
	}
	frames := []struct{ id, fields string }{
		{ids[0], `,"order_status":"new"`},
		{ids[0], `,"cum_qty":0.25`},
		{ids[1], ``},
		{ids[2], `,"order_status":"filled"`},
		{ids[3], `,"cum_qty":0.5`},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.CloseNow() }()
		for _, frame := range frames {
			client, err := spotClientID(frame.id)
			if err != nil {
				t.Error(err)
				return
			}
			raw := fmt.Sprintf(`{"channel":"executions","data":[{"cl_ord_id":%q,"order_id":"123"%s}]}`, client, frame.fields)
			if conn.Write(r.Context(), websocket.MessageText, []byte(raw)) != nil {
				return
			}
		}
		_, _, _ = conn.Read(r.Context())
	}))
	defer srv.Close()
	c := &remoteSpot{wire: &progressStreamWire{&krakenSpot{}}, venue: "kraken", reportStatus: func(bool, string) {}, reportDiag: func(health.Diagnostic) {}, streamURL: "ws" + strings.TrimPrefix(srv.URL, "http"), progress: make(map[string]spotUpdate)}
	for i := 0; i < spotProgressLimit-2; i++ {
		c.progress[fmt.Sprint(i)] = spotUpdate{quantity: "0"}
	}
	c.progress[ids[0]] = spotUpdate{quantity: "0.5", status: fwtrading.VenueStatusCancelled}
	out := make(chan fwtrading.Event, 10)
	_, err := c.stream(t.Context(), out)
	if err == nil || !strings.Contains(err.Error(), "capacity exceeded") {
		t.Fatalf("stream: %v", err)
	}
	if len(c.progress) != spotProgressLimit {
		t.Fatalf("progress count: %d", len(c.progress))
	}
	if got := c.progress[ids[0]]; got.quantity != "0.5" || got.status != fwtrading.VenueStatusCancelled {
		t.Fatalf("lost progress: %+v", got)
	}
	if _, ok := c.progress[ids[1]]; ok {
		t.Fatal("recorded absent progress")
	}
	if got := c.progress[ids[2]]; got.quantity != "" || got.status != fwtrading.VenueStatusFilled {
		t.Fatalf("terminal progress: %+v", got)
	}
	if _, ok := c.progress[ids[3]]; ok {
		t.Fatal("overflow inserted")
	}
	orders := 0
	for len(out) > 0 {
		if (<-out).Kind == fwtrading.EventOrder {
			orders++
		}
	}
	if orders != 4 {
		t.Fatalf("delivered %d orders", orders)
	}
}

func TestRemoteSpotStatusOnlyHistory(t *testing.T) {
	id, err := domain.NewExternalID()
	if err != nil {
		t.Fatal(err)
	}
	wire := &lagSpotWire{snapshot: fwtrading.Snapshot{Status: fwtrading.VenueStatusOpen, FilledQuantity: "0"}}
	c := &remoteSpot{wire: wire, progress: map[string]spotUpdate{id.String(): {status: fwtrading.VenueStatusCancelled}}}
	ref := fwtrading.OrderRef{ClientOrderID: id.String(), Symbol: "BTCUSD"}
	if _, _, err := c.Lookup(t.Context(), ref); err == nil {
		t.Fatal("accepted lagging status")
	}
	wire.snapshot.Status = fwtrading.VenueStatusCancelled
	if _, _, err := c.Lookup(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	if len(c.progress) != 0 {
		t.Fatal("retained reconciled status")
	}
}
