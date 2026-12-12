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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/health"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/officer/internal/polltest"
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
	snapshot   fwtrading.Snapshot
	historyErr error
}

func (w *lagSpotWire) history(context.Context, fwtrading.OrderRef, remotePair, string) (fwtrading.Snapshot, error) {
	return w.snapshot, w.historyErr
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
			updates, err := (&krakenSpot{}).updates([]byte(raw), nil)
			if (err != nil) != tc.fail {
				t.Fatalf("updates: %+v, %v", updates, err)
			}
			if !tc.fail && (len(updates) != 1 || updates[0].status != tc.status || updates[0].quantity != tc.quantity) {
				t.Fatalf("updates: %+v", updates)
			}
		})
	}
	raw := fmt.Sprintf(`{"action":"update","arg":{"instType":"SPOT","channel":"orders"},"data":[{"clientOid":%q,"orderId":"123","status":"live"}]}`, client)
	if _, err := (&bitgetSpot{}).updates([]byte(raw), nil); err == nil {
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
	}))
	defer srv.Close()
	c := &remoteSpot{wire: &progressStreamWire{&krakenSpot{}}, venue: "kraken", reportStatus: func(bool, string) {}, reportDiag: func(health.Diagnostic) {}, streamURL: "ws" + strings.TrimPrefix(srv.URL, "http"), progress: make(map[string]spotUpdate)}
	for i := 0; i < spotProgressLimit-3; i++ {
		if err := c.rememberOrder(fmt.Sprint(i), ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range ids[:3] {
		if err := c.rememberOrder(id, "123"); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.rememberOrder(ids[3], "456"); err == nil {
		t.Fatal("tracking exceeded capacity")
	}
	c.progress[ids[0]] = spotUpdate{quantity: "0.5", status: fwtrading.VenueStatusCancelled}
	out := make(chan fwtrading.Event, 10)
	_, err := c.stream(t.Context(), out)
	if err == nil || strings.Contains(err.Error(), "capacity exceeded") {
		t.Fatalf("stream: %v", err)
	}
	if len(c.progress) != 4 {
		t.Fatalf("progress count: %d", len(c.progress))
	}
	if got := c.progress[ids[0]]; got.quantity != "0.5" || got.status != fwtrading.VenueStatusCancelled {
		t.Fatalf("lost progress: %+v", got)
	}
	if _, ok := c.progress[ids[1]]; !ok {
		t.Fatal("lost order existence")
	}
	if got := c.progress[ids[2]]; got.quantity != "" || got.status != fwtrading.VenueStatusFilled {
		t.Fatalf("terminal progress: %+v", got)
	}
	if got := c.progress[ids[3]]; got.quantity != "0.5" {
		t.Fatal("untracked own order lost progress")
	}
	wire := &lagSpotWire{snapshot: fwtrading.Snapshot{Status: fwtrading.VenueStatusOpen, FilledQuantity: "0"}}
	c.wire = wire
	c.ReleaseOrder(fmt.Sprint(0))
	if _, _, err := c.Lookup(t.Context(), fwtrading.OrderRef{ClientOrderID: ids[3], Symbol: "BTCUSD"}); err == nil {
		t.Fatal("restart accepted lagging history")
	}
	c.ReleaseOrder(ids[3])
	if _, exists := c.progress[ids[3]]; exists {
		t.Fatal("unknown order left progress")
	}
	if _, exists := c.orders[ids[3]]; exists {
		t.Fatal("unknown order left mapping")
	}
	orders := 0
	for len(out) > 0 {
		if (<-out).Kind == fwtrading.EventOrder {
			orders++
		}
	}
	if orders != 5 {
		t.Fatalf("delivered %d orders", orders)
	}
	c.wire = &progressStreamWire{&krakenSpot{}}
	c.progress = make(map[string]spotUpdate, spotProgressLimit)
	for i := 0; i < spotProgressLimit; i++ {
		c.progress[fmt.Sprint(i)] = spotUpdate{quantity: "0"}
	}
	_, err = c.stream(t.Context(), out)
	if err == nil || !strings.Contains(err.Error(), "progress capacity exceeded") || len(c.progress) != spotProgressLimit {
		t.Fatalf("progress bound: count=%d err=%v", len(c.progress), err)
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

func TestRemoteSpotOrderIDUpdatesAndRelease(t *testing.T) {
	external, err := domain.NewExternalID()
	if err != nil {
		t.Fatal(err)
	}
	id := external.String()
	clientID, err := spotClientID(id)
	if err != nil {
		t.Fatal(err)
	}
	frames := []string{
		fmt.Sprintf(`{"channel":"executions","data":[{"cl_ord_id":%q,"order_id":"known","order_status":"new"}]}`, clientID),
		`{"channel":"executions","data":[{"order_id":"outside","cum_qty":"invalid","order_status":"unknown"}]}`,
		`{"channel":"executions","data":[{"order_id":"known","cum_qty":0.5}]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.CloseNow() }()
		for _, frame := range frames {
			if conn.Write(r.Context(), websocket.MessageText, []byte(frame)) != nil {
				return
			}
		}
	}))
	defer srv.Close()
	wire := &lagSpotWire{snapshot: fwtrading.Snapshot{VenueOrderID: "known", Status: fwtrading.VenueStatusOpen, FilledQuantity: "0"}}
	c := &remoteSpot{wire: wire}
	if _, _, err := c.Lookup(t.Context(), fwtrading.OrderRef{ClientOrderID: id, Symbol: "BTCUSD", VenueOrderID: "known"}); err != nil {
		t.Fatal(err)
	}
	c.wire = &progressStreamWire{&krakenSpot{}}
	c.venue, c.streamURL = "kraken", "ws"+strings.TrimPrefix(srv.URL, "http")
	c.reportStatus = func(bool, string) {}
	c.reportDiag = func(health.Diagnostic) {}
	out := make(chan fwtrading.Event, 10)
	_, _ = c.stream(t.Context(), out)
	if c.progress[id].quantity != "0.5" {
		t.Fatal("order-only update was not resolved")
	}
	events := 0
	for len(out) > 0 {
		event := <-out
		if event.Kind == fwtrading.EventOrder {
			events++
			if event.Ref.ClientOrderID != id {
				t.Fatal("wrong order correlation")
			}
		}
	}
	if events != 2 {
		t.Fatalf("order events=%d", events)
	}
	c.ReleaseOrder(id)
	if len(c.progress) != 0 || len(c.orders) != 0 {
		t.Fatal("released order retained")
	}
	// The worker releases unknown orders after receiving their notification.
	out = make(chan fwtrading.Event, 10)
	_, _ = c.stream(t.Context(), out)
	for len(out) > 0 {
		event := <-out
		if event.Kind == fwtrading.EventOrder {
			c.ReleaseOrder(event.Ref.ClientOrderID)
		}
	}
	if len(c.progress) != 0 || len(c.orders) != 0 {
		t.Fatal("unknown order retained")
	}
	for i := 0; i < spotProgressLimit; i++ {
		if err := c.rememberOrder(fmt.Sprint(i), ""); err != nil {
			t.Fatal(err)
		}
	}
	c.ReleaseOrder("0")
	if err := c.rememberOrder(id, "known"); err != nil {
		t.Fatal("release did not free capacity")
	}
}

func TestRemoteSpotReleasesUnknownOrderBurst(t *testing.T) {
	known, err := domain.NewExternalID()
	if err != nil {
		t.Fatal(err)
	}
	knownClient, err := spotClientID(known.String())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.CloseNow() }()
		for i := 0; i <= spotProgressLimit; i++ {
			id, err := domain.NewExternalID()
			if err != nil {
				t.Error(err)
				return
			}
			client, err := spotClientID(id.String())
			if err != nil {
				t.Error(err)
				return
			}
			raw := fmt.Sprintf(`{"channel":"executions","data":[{"cl_ord_id":%q,"order_id":%q,"cum_qty":1}]}`, client, fmt.Sprint(i))
			if conn.Write(r.Context(), websocket.MessageText, []byte(raw)) != nil {
				return
			}
		}
		raw := fmt.Sprintf(`{"channel":"executions","data":[{"cl_ord_id":%q,"order_id":"known","cum_qty":0.5}]}`, knownClient)
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(raw))
	}))
	defer srv.Close()
	c := &remoteSpot{wire: &progressStreamWire{&krakenSpot{}}, venue: "kraken", streamURL: "ws" + strings.TrimPrefix(srv.URL, "http"), reportStatus: func(bool, string) {}, reportDiag: func(health.Diagnostic) {}}
	if err := c.rememberOrder(known.String(), "known"); err != nil {
		t.Fatal(err)
	}
	out := make(chan fwtrading.Event)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for event := range out {
			if event.Kind == fwtrading.EventOrder && event.Ref.ClientOrderID != known.String() {
				c.ReleaseOrder(event.Ref.ClientOrderID)
			}
		}
	}()
	_, err = c.stream(t.Context(), out)
	close(out)
	<-done
	if err == nil || strings.Contains(err.Error(), "capacity") {
		t.Fatalf("stream=%v", err)
	}
	if len(c.orders) != 1 || len(c.progress) != 1 || c.progress[known.String()].quantity != "0.5" {
		t.Fatal("unknown events retained or blocked a known order")
	}
}

type capacitySpotWire struct {
	spotWire
	placed bool
}

func (*capacitySpotWire) route(fwtrading.Order) (string, error) { return "", nil }
func (*capacitySpotWire) catalogue(context.Context) (map[string]remotePair, error) {
	return map[string]remotePair{"BTCUSD": {active: true}}, nil
}
func (w *capacitySpotWire) place(context.Context, fwtrading.Order, remotePair, string, string) (string, error) {
	w.placed = true
	return "venue", nil
}

func TestRemoteSpotCapacityRefusesBeforeSend(t *testing.T) {
	wire := &capacitySpotWire{}
	c := &remoteSpot{wire: wire}
	for i := 0; i < spotProgressLimit; i++ {
		if err := c.rememberOrder(fmt.Sprint(i), ""); err != nil {
			t.Fatal(err)
		}
	}
	id, err := domain.NewExternalID()
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Send(t.Context(), fwtrading.Order{ClientOrderID: id.String(), Symbol: "BTCUSD", Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, Quantity: "1"})
	if !errors.Is(err, fwtrading.ErrRejected) || wire.placed {
		t.Fatal("capacity refusal left an unknown send outcome")
	}
}

func TestKrakenUnmatchedStreamRequestsPendingOrders(t *testing.T) {
	orders := map[string]string{"pending-a": "", "pending-b": "", "acknowledged": "known"}
	updates, err := (&krakenSpot{}).updates([]byte(`{"channel":"executions","data":[{"order_id":"new","order_status":"filled","cum_qty":1}]}`), orders)
	if err != nil || len(updates) != 3 {
		t.Fatalf("updates=%+v err=%v", updates, err)
	}
	seen := map[string]bool{}
	for _, update := range updates {
		if update.ref.ClientOrderID == "" {
			if update.ref.VenueOrderID != "new" || update.quantity != "1" {
				t.Fatalf("lost progress: %+v", update)
			}
			continue
		}
		if update.ref.VenueOrderID != "" || orders[update.ref.ClientOrderID] != "" || update.quantity != "" || update.status != "" {
			t.Fatalf("unexpected correlation: %+v", update)
		}
		seen[update.ref.ClientOrderID] = true
	}
	if !seen["pending-a"] || !seen["pending-b"] {
		t.Fatal("pending order missed")
	}
}

func TestKrakenProgressBeforeAcknowledgement(t *testing.T) {
	external, err := domain.NewExternalID()
	if err != nil {
		t.Fatal(err)
	}
	id := external.String()
	client, err := spotClientID(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, sameFrame := range []bool{false, true} {
		raw := `{"channel":"executions","data":[{"order_id":"foreign","cum_qty":1},{"order_id":"known","order_status":"filled","cum_qty":1}]}`
		if sameFrame {
			raw = fmt.Sprintf(`{"channel":"executions","data":[{"cl_ord_id":%q,"order_id":"known"},{"order_id":"known","order_status":"filled","cum_qty":1}]}`, client)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = conn.CloseNow() }()
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(raw))
		}))
		c := &remoteSpot{wire: &progressStreamWire{&krakenSpot{}}, venue: "kraken", streamURL: "ws" + strings.TrimPrefix(srv.URL, "http"), reportStatus: func(bool, string) {}, reportDiag: func(health.Diagnostic) {}}
		if err := c.rememberOrder(id, ""); err != nil {
			t.Fatal(err)
		}
		out := make(chan fwtrading.Event)
		done := make(chan struct{})
		go func() { defer close(done); _, _ = c.stream(t.Context(), out) }()
		<-out // Connected.
		<-out // The foreign row requests lookup while the stream blocks on the next delivery.
		c.progressMu.Lock()
		_, held := c.progress["venue:foreign"]
		c.progressMu.Unlock()
		if !sameFrame && !held {
			t.Fatal("foreign progress was not held while awaiting an ID")
		}
		go func() {
			for range out {
			}
		}()
		<-done
		close(out)
		wire := &lagSpotWire{snapshot: fwtrading.Snapshot{VenueOrderID: "known", Status: fwtrading.VenueStatusOpen, FilledQuantity: "0"}}
		c.wire = wire
		ref := fwtrading.OrderRef{ClientOrderID: id, VenueOrderID: "known", Symbol: "BTCUSD"}
		if _, _, err := c.Lookup(t.Context(), ref); err == nil {
			t.Fatal("acknowledgement lost early fill")
		}
		if _, held := c.progress["venue:foreign"]; held {
			t.Fatal("foreign progress retained after the last ID was known")
		}
		wire.snapshot.Status = fwtrading.VenueStatusFilled
		wire.snapshot.FilledQuantity = "1"
		if _, found, err := c.Lookup(t.Context(), ref); err != nil || !found {
			t.Fatalf("caught up: %v %v", found, err)
		}
		if len(c.progress) != 0 {
			t.Fatal("caught-up progress retained")
		}
		c.ReleaseOrder(id)
		updates, err := (&krakenSpot{}).updates([]byte(`{"channel":"executions","data":[{"order_id":"foreign","cum_qty":1}]}`), c.orders)
		if err != nil || len(updates) != 0 || len(c.progress) != 0 {
			t.Fatalf("foreign updates=%v err=%v", updates, err)
		}
		srv.Close()
	}
}

func TestSpotIDOnlyEvidenceBeforeTracking(t *testing.T) {
	external, err := domain.NewExternalID()
	if err != nil {
		t.Fatal(err)
	}
	id := external.String()
	client, err := spotClientID(id)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.CloseNow() }()
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"channel":"executions","data":[{"cl_ord_id":%q,"order_id":"known"}]}`, client)))
	}))
	defer srv.Close()
	c := &remoteSpot{wire: &progressStreamWire{&krakenSpot{}}, venue: "kraken", streamURL: "ws" + strings.TrimPrefix(srv.URL, "http"), reportStatus: func(bool, string) {}, reportDiag: func(health.Diagnostic) {}}
	_, _ = c.stream(t.Context(), make(chan fwtrading.Event, 10))
	c.wire = &lagSpotWire{historyErr: errSpotOrderAbsent}
	if _, found, err := c.Lookup(t.Context(), fwtrading.OrderRef{ClientOrderID: id, Symbol: "BTCUSD"}); err == nil || found {
		t.Fatalf("lost existence: found=%v err=%v", found, err)
	}
	c.ReleaseOrder(id)
	if len(c.progress) != 0 {
		t.Fatal("unknown order retained")
	}
}

func TestKrakenFrameRecordedBeforeDelivery(t *testing.T) {
	for _, identifyFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(identifyFirst), func(t *testing.T) {
			var ids, clients [2]string
			for i := range ids {
				id, err := domain.NewExternalID()
				if err != nil {
					t.Fatal(err)
				}
				ids[i] = id.String()
				if clients[i], err = spotClientID(ids[i]); err != nil {
					t.Fatal(err)
				}
			}
			identity := fmt.Sprintf(`{"cl_ord_id":%q,"order_id":"second"}`, clients[1])
			fill := `{"order_id":"second","order_status":"filled","cum_qty":1}`
			rows := fill + "," + identity
			if identifyFirst {
				rows = identity + "," + fill
			}
			rows = fmt.Sprintf(`{"cl_ord_id":%q,"order_id":"first"},`, clients[0]) + rows
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer func() { _ = conn.CloseNow() }()
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"channel":"executions","data":[`+rows+`]}`))
				_, _, _ = conn.Read(r.Context())
			}))
			defer srv.Close()
			wire := &lagSpotWire{spotWire: &krakenSpot{}, historyErr: errSpotOrderAbsent}
			c := &remoteSpot{wire: &progressStreamWire{wire}, venue: "kraken", streamURL: "ws" + strings.TrimPrefix(srv.URL, "http"), reportStatus: func(bool, string) {}, reportDiag: func(health.Diagnostic) {}}
			for _, id := range ids {
				if err := c.rememberOrder(id, ""); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := make(chan fwtrading.Event)
			done := make(chan struct{})
			go func() { defer close(done); _, _ = c.stream(ctx, out) }()
			<-out // The connection event. The first order's event stays undelivered.
			polltest.Until(func() bool {
				c.progressMu.Lock()
				defer c.progressMu.Unlock()
				_, recorded := c.progress[ids[0]]
				return recorded
			})
			if _, found, err := c.Lookup(ctx, fwtrading.OrderRef{ClientOrderID: ids[1], Symbol: "BTCUSD"}); err == nil || found {
				t.Fatalf("absence before delivery: %v %v", found, err)
			}
			c.progressMu.Lock()
			progress := c.progress[ids[1]]
			c.progressMu.Unlock()
			if progress.quantity != "1" || progress.status != fwtrading.VenueStatusFilled {
				t.Fatalf("progress=%+v", progress)
			}
			cancel()
			<-done
		})
	}
}
