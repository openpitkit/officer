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
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/health"
	"go.openpit.dev/officer/framework/secret"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/officer/internal/symbolsearch"
	"go.openpit.dev/officer/internal/vendorhttp"
)

type remotePair struct {
	base, quote, name      string
	active                 bool
	minQty, minCost, tick  string
	lotDigits, priceDigits string
}

type spotWire interface {
	account(context.Context) (string, error)
	catalogue(context.Context) (map[string]remotePair, error)
	route(fwtrading.Order) (string, error)
	place(context.Context, fwtrading.Order, remotePair, string, string) (string, error)
	history(context.Context, fwtrading.OrderRef, remotePair, string) (fwtrading.Snapshot, error)
	activate(context.Context, *websocket.Conn) error
	updates([]byte) ([]fwtrading.OrderRef, error)
	ping() string
	pong([]byte) bool
}

type remoteSpot struct {
	wire             spotWire
	pairs            atomic.Pointer[map[string]remotePair]
	venue, streamURL string
	lifecycle        streamLifecycle
	reportStatus     health.StatusReporter
	reportDiag       health.DiagnosticReporter
	redact           func(string) string
}

var errSpotSubscription = errors.New("venue refused private stream subscription")

func newRemoteSpot(venue, url string, connection domain.TradingConnection, wire spotWire) (*remoteSpot, error) {
	_, redact, err := secret.CredentialRedactor(connection.Credentials)
	if err != nil {
		return nil, err
	}
	return &remoteSpot{wire: wire, venue: venue, streamURL: url, redact: redact.Replace}, nil
}

func (c *remoteSpot) CheckAccount(ctx context.Context) (fwtrading.AccountInfo, error) {
	identity, err := c.wire.account(ctx)
	if err != nil {
		return fwtrading.AccountInfo{}, err
	}
	if strings.TrimSpace(identity) == "" || c.redact(identity) != identity {
		return fwtrading.AccountInfo{}, fmt.Errorf("%s: invalid account identity: %w", c.venue, domain.ErrUpstream)
	}
	return fwtrading.AccountInfo{Identity: identity}, nil
}

func (c *remoteSpot) VerifySymbol(ctx context.Context, symbol string) (fwtrading.SymbolVerification, error) {
	pairs, err := c.wire.catalogue(ctx)
	if err != nil {
		return fwtrading.SymbolVerification{}, err
	}
	row, found := pairs[symbol]
	if !found {
		return fwtrading.SymbolVerification{}, nil
	}
	return fwtrading.SymbolVerification{Exists: true, Tradable: row.active, Details: row.base + "/" + row.quote}, nil
}

func (c *remoteSpot) SearchSymbols(ctx context.Context, query string) ([]fwtrading.SymbolMatch, error) {
	matches := []fwtrading.SymbolMatch{}
	if strings.TrimSpace(query) == "" {
		return matches, nil
	}
	pairs, err := c.wire.catalogue(ctx)
	if err != nil {
		return nil, err
	}
	for _, symbol := range symbolsearch.Rank(pairs, query) {
		pair := pairs[symbol]
		matches = append(matches, fwtrading.SymbolMatch{Symbol: symbol, Name: pair.base + "/" + pair.quote, BaseAsset: pair.base, QuoteAsset: pair.quote, Class: "crypto", Exchange: c.venue, Tradable: pair.active})
	}
	return matches, nil
}

func spotScale(raw string) (int32, error) {
	digits, err := strconv.ParseUint(raw, 10, 8)
	if err != nil || digits > 28 {
		return 0, fmt.Errorf("invalid venue precision: %w", domain.ErrUpstream)
	}
	return int32(digits), nil
}

func (c *remoteSpot) validate(order fwtrading.Order) (string, error) {
	if order.AmountKind != domain.OrderAmountKindQuantity || order.VenueAccount != "" || (order.Side != domain.OrderSideBuy && order.Side != domain.OrderSideSell) {
		return "", fmt.Errorf("%w: %s requires a quantity order on the authenticated account", fwtrading.ErrUnsupported, c.venue)
	}
	if _, err := parsePlainDecimal(order.Quantity, true); err != nil {
		return "", fmt.Errorf("%w: positive quantity required", fwtrading.ErrRejected)
	}
	if order.LimitPrice != "" {
		if _, err := parsePlainDecimal(order.LimitPrice, true); err != nil {
			return "", fmt.Errorf("%w: positive limit price required", fwtrading.ErrRejected)
		}
	}
	return c.wire.route(order)
}

func (c *remoteSpot) PreCheck(ctx context.Context, order fwtrading.Order) error {
	if _, err := c.validate(order); err != nil {
		return err
	}
	pairs, err := c.wire.catalogue(ctx)
	if err != nil {
		return err
	}
	c.pairs.Store(&pairs)
	pair, ok := pairs[order.Symbol]
	if !ok || !pair.active {
		return fmt.Errorf("%w: symbol must allow spot trading", fwtrading.ErrRejected)
	}
	qty, err := parsePlainDecimal(order.Quantity, true)
	if err != nil {
		return fmt.Errorf("%w: invalid quantity", fwtrading.ErrRejected)
	}
	scale, err := spotScale(pair.lotDigits)
	if err != nil {
		return err
	}
	if !qty.Equal(qty.Truncate(scale)) {
		return fmt.Errorf("%w: quantity exceeds instrument precision", fwtrading.ErrRejected)
	}
	if pair.minQty != "" {
		minQty, err := parsePlainDecimal(pair.minQty, true)
		if err != nil {
			return fmt.Errorf("invalid venue minimum: %w", domain.ErrUpstream)
		}
		if qty.LessThan(minQty) {
			return fmt.Errorf("%w: below venue minimum quantity", fwtrading.ErrRejected)
		}
	}
	if order.LimitPrice == "" {
		return nil
	}
	price, err := parsePlainDecimal(order.LimitPrice, true)
	if err != nil {
		return fmt.Errorf("%w: invalid limit price", fwtrading.ErrRejected)
	}
	if pair.tick != "" {
		tick, err := parsePlainDecimal(pair.tick, true)
		if err != nil {
			return fmt.Errorf("invalid venue tick: %w", domain.ErrUpstream)
		}
		if !price.Mod(tick).IsZero() {
			return fmt.Errorf("%w: price must meet venue tick", fwtrading.ErrRejected)
		}
	} else {
		digits, err := spotScale(pair.priceDigits)
		if err != nil {
			return err
		}
		if !price.Equal(price.Truncate(digits)) {
			return fmt.Errorf("%w: price exceeds instrument precision", fwtrading.ErrRejected)
		}
	}
	if pair.minCost != "" {
		cost, err := parsePlainDecimal(pair.minCost, false)
		if err != nil {
			return fmt.Errorf("invalid venue minimum cost: %w", domain.ErrUpstream)
		}
		if qty.Mul(price).LessThan(cost) {
			return fmt.Errorf("%w: below venue minimum value", fwtrading.ErrRejected)
		}
	}
	return nil
}

// Sending follows a fresh precheck. Recovery after a restart loads the
// catalogue on demand and shares it across the outstanding orders.
func (c *remoteSpot) instrument(ctx context.Context, symbol string) (remotePair, error) {
	if cached := c.pairs.Load(); cached != nil {
		if pair, ok := (*cached)[symbol]; ok {
			return pair, nil
		}
	}
	pairs, err := c.wire.catalogue(ctx)
	if err != nil {
		return remotePair{}, err
	}
	c.pairs.Store(&pairs)
	pair, ok := pairs[symbol]
	if !ok {
		return remotePair{}, fmt.Errorf("%s: unknown instrument: %w", c.venue, domain.ErrUpstream)
	}
	return pair, nil
}

func (c *remoteSpot) Send(ctx context.Context, order fwtrading.Order) (fwtrading.Ack, error) {
	tif, err := c.validate(order)
	if err != nil {
		return fwtrading.Ack{}, err
	}
	clientID, err := spotClientID(order.ClientOrderID)
	if err != nil {
		return fwtrading.Ack{}, err
	}
	pair, err := c.instrument(ctx, order.Symbol)
	if err != nil {
		return fwtrading.Ack{}, err
	}
	if !pair.active {
		return fwtrading.Ack{}, fmt.Errorf("%w: inactive instrument", fwtrading.ErrRejected)
	}
	venueID, err := c.wire.place(ctx, order, pair, clientID, tif)
	if err != nil {
		return fwtrading.Ack{}, err
	}
	if venueID == "" {
		return fwtrading.Ack{}, fmt.Errorf("%s: missing acknowledgement: %w", c.venue, domain.ErrUpstream)
	}
	return fwtrading.Ack{VenueOrderID: venueID}, nil
}

func (c *remoteSpot) Lookup(ctx context.Context, ref fwtrading.OrderRef) (fwtrading.Snapshot, bool, error) {
	clientID, err := spotClientID(ref.ClientOrderID)
	if err != nil || ref.Symbol == "" {
		return fwtrading.Snapshot{}, false, errors.New("spot lookup requires symbol and client order id")
	}
	pair, err := c.instrument(ctx, ref.Symbol)
	if err != nil {
		return fwtrading.Snapshot{}, false, err
	}
	snapshot, err := c.wire.history(ctx, ref, pair, clientID)
	if err != nil {
		return fwtrading.Snapshot{}, false, err
	}
	return snapshot, true, nil
}

func (c *remoteSpot) SetStatusReporter(report health.StatusReporter)         { c.reportStatus = report }
func (c *remoteSpot) SetDiagnosticReporter(report health.DiagnosticReporter) { c.reportDiag = report }
func (c *remoteSpot) Close()                                                 { c.lifecycle.close() }

const spotReconnectMax = 30 * time.Second

func (c *remoteSpot) Subscribe(ctx context.Context) (<-chan fwtrading.Event, error) {
	return c.lifecycle.subscribe(ctx, c.venue, time.Second, spotReconnectMax, errSpotSubscription, c.stream, c.reportStatus, c.reportDiag, c.redact)
}

// The stream is a notification, never proof that every fill has arrived.
// EventOrder requests the same full history used after reconnection.
func (c *remoteSpot) stream(ctx context.Context, out chan<- fwtrading.Event) (bool, error) {
	handshake, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	conn, err := vendorhttp.DialStream(handshake, c.venue, c.streamURL)
	if err != nil {
		return false, err
	}
	defer func() {
		if err := conn.CloseNow(); err != nil {
			slog.Debug("close private spot stream failed", "venue", c.venue)
		}
	}()
	conn.SetReadLimit(4 << 20)
	if err := c.wire.activate(handshake, conn); err != nil {
		return false, err
	}
	stop()
	run, cancel := context.WithCancel(ctx)
	var awaitingPong atomic.Bool
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	go func() {
		defer close(done)
		failures := make(chan error, 1)
		vendorhttp.PingLoop(run, 25*time.Second, func(ctx context.Context) error {
			if awaitingPong.Swap(true) {
				return errors.New("private venue heartbeat timed out")
			}
			write, stop := context.WithTimeout(ctx, 5*time.Second)
			defer stop()
			return conn.Write(write, websocket.MessageText, []byte(c.wire.ping()))
		}, failures)
		cancel()
	}()
	session, err := connectStream(run, out, spotReconnectMax, c.reportStatus)
	if err != nil {
		return false, err
	}
	for {
		read, stop := context.WithTimeout(run, 45*time.Second)
		kind, data, err := conn.Read(read)
		stop()
		if err != nil {
			return session.healthy(), errors.New("private venue stream ended")
		}
		if kind == websocket.MessageText && c.wire.pong(data) {
			awaitingPong.Store(false)
			continue
		}
		updates, err := c.wire.updates(data)
		if err != nil || kind != websocket.MessageText {
			c.reportDiag(*venueStreamUnparsable(health.DiagWarn, "Unreadable "+c.venue+" order update.", venueStreamReconciled))
			return session.healthy(), errors.New("invalid private venue stream frame")
		}
		for _, ref := range updates {
			if err := session.deliver(fwtrading.Event{Kind: fwtrading.EventOrder, Ref: ref}); err != nil {
				return session.healthy(), err
			}
		}
	}
}

func readSpotFrame(ctx context.Context, conn *websocket.Conn, out any) error {
	kind, raw, err := conn.Read(ctx)
	if err != nil || kind != websocket.MessageText || json.Unmarshal(raw, out) != nil {
		return errors.New("invalid private stream handshake")
	}
	return nil
}

func spotSnapshot(id string, status fwtrading.VenueStatus, amount, filled string, entries []spotTrade, pair remotePair) (fwtrading.Snapshot, error) {
	requested, err := parsePlainDecimal(amount, true)
	total, totalErr := parsePlainDecimal(filled, false)
	if err != nil || totalErr != nil || total.GreaterThan(requested) || (status == fwtrading.VenueStatusFilled) != total.Equal(requested) {
		return fwtrading.Snapshot{}, fmt.Errorf("inconsistent venue order quantities: %w", domain.ErrUpstream)
	}
	executions := make([]fillExecution, len(entries))
	seen := make(map[string]bool, len(entries))
	for i, x := range entries {
		qty, qtyErr := parsePlainDecimal(x.quantity, true)
		price, priceErr := parsePlainDecimal(x.price, true)
		fee, feeErr := domain.ParseEngineDecimal(x.fee)
		if x.id == "" || seen[x.id] || qtyErr != nil || priceErr != nil || feeErr != nil || x.at.IsZero() || (!fee.IsZero() && x.currency == "") {
			return fwtrading.Snapshot{}, fmt.Errorf("unreadable or duplicate spot trade: %w", domain.ErrUpstream)
		}
		seen[x.id] = true
		executions[i] = fillExecution{quantity: qty, price: price, at: x.at}
		if !fee.IsZero() {
			executions[i].commission = &domain.Commission{Amount: fee.String(), Currency: x.currency}
		}
	}
	fills, sum, ok := fillChain(executions, requested, status)
	if !ok || !sum.Equal(total) {
		return fwtrading.Snapshot{}, fmt.Errorf("incomplete spot trade history: %w", domain.ErrUpstream)
	}
	for i := range fills {
		fills[i].VenueTradeID = entries[i].id
		fills[i].CommissionLeg = commissionLeg(entries[i].currency, pair.base, pair.quote)
	}
	return fwtrading.Snapshot{VenueOrderID: id, Status: status, FilledQuantity: total.String(), Fills: fills}, nil
}

type spotTrade struct {
	id, quantity, price, fee, currency string
	at                                 time.Time
}
