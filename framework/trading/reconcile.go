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
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/shopspring/decimal"
	"go.openpit.dev/officer/framework/domain"
)

const (
	missingOrderGrace     = 2 * time.Minute
	maxVenueDecimalLength = 40
)

func parseVenueDecimal(value, field string, positive, signed bool) (decimal.Decimal, error) {
	if len(value) == 0 || len(value) > maxVenueDecimalLength {
		return decimal.Zero, fmt.Errorf("trading: invalid %s length", field)
	}
	point := false
	start := 0
	if signed && value[0] == '-' {
		start = 1
	}
	for i, digit := range value {
		if i < start {
			continue
		}
		if digit == '.' && !point && i > start && i < len(value)-1 {
			point = true
			continue
		}
		if digit < '0' || digit > '9' {
			return decimal.Zero, fmt.Errorf("trading: %s must be a plain decimal with an allowed sign", field)
		}
	}
	d, err := domain.ParseEngineDecimal(value)
	if err != nil || (positive && !d.IsPositive()) {
		return decimal.Zero, fmt.Errorf("trading: invalid %s", field)
	}
	return d, nil
}

func cumulative(detail domain.OrderDetail) (decimal.Decimal, error) {
	total := decimal.Zero
	for _, trade := range detail.Trades {
		qty, err := positiveDecimal(trade.Quantity, "stored trade quantity")
		if err != nil {
			return decimal.Zero, err
		}
		total = total.Add(qty)
	}
	return total, nil
}

func positiveDecimal(value, field string) (decimal.Decimal, error) {
	d, err := domain.ParseEngineDecimal(value)
	if err != nil || !d.IsPositive() {
		return decimal.Zero, fmt.Errorf("trading: invalid %s", field)
	}
	return d, nil
}

func fillQuantities(fill Fill) (qty, cum decimal.Decimal, err error) {
	qty, err = parseVenueDecimal(fill.Quantity, "fill quantity", false, false)
	if err != nil {
		return
	}
	cum, err = parseVenueDecimal(fill.CumQuantity, "cumulative fill quantity", false, false)
	if err != nil {
		return
	}
	if _, err = parseVenueDecimal(fill.Price, "fill price", true, false); err != nil {
		return
	}
	if _, err = parseVenueDecimal(fill.LeavesQuantity, "fill leaves quantity", false, false); err != nil {
		return
	}
	if fill.CommissionLeg != "" {
		if fill.CommissionLeg != CommissionLegBase && fill.CommissionLeg != CommissionLegQuote {
			err = fmt.Errorf("trading: fill CommissionLeg %q is invalid", fill.CommissionLeg)
			return
		}
		if fill.Commission == nil {
			err = errors.New("trading: fill CommissionLeg requires Commission")
			return
		}
	}
	if fill.Commission != nil {
		if _, err = parseVenueDecimal(fill.Commission.Amount, "fill commission amount", false, true); err != nil {
			return
		}
		if fill.Commission.Currency == "" {
			err = errors.New("trading: fill commission currency is empty")
		}
	}
	return
}

func (w *worker) applyFill(link domain.VenueOrder, order domain.Order, fill Fill) error {
	_, cum, err := fillQuantities(fill)
	if err != nil {
		return err
	}
	commission := fill.Commission
	if commission != nil {
		translated := *commission
		switch fill.CommissionLeg {
		case CommissionLegBase:
			translated.Currency = order.BaseAsset
		case CommissionLegQuote:
			translated.Currency = order.QuoteAsset
		}
		commission = &translated
	}
	status := domain.OrderStatusPartiallyFilled
	if fill.Final {
		status = domain.OrderStatusFilled
	}
	identity := "fill:" + cum.String()
	if fill.VenueTradeID != "" {
		identity = "trade:" + fill.VenueTradeID
	}
	err = w.r.sink(context.WithoutCancel(w.r.ctx), domain.ExecutionReportInput{
		VenueTradeID: fill.VenueTradeID,
		ExternalID:   reportID(link.ClientOrderID, identity),
		Order:        link.Order, OrderStatus: status,
		FillQuantity: fill.Quantity, FillPrice: fill.Price,
		LeavesQuantity: fill.LeavesQuantity, Commission: commission,
	})
	if err != nil && !errors.Is(err, domain.ErrAlreadyExists) {
		return err
	}
	return nil
}

func (w *worker) handleEvent(event Event) {
	if event.Kind == EventConnected {
		w.reconcileAll()
		// The outage that lost an answer may have lost the stream with it.
		for coid := range w.late {
			w.reconcileClientID(coid)
		}
		w.intakeFees()
		return
	}
	if event.Kind != EventFill && event.Kind != EventOrder {
		w.log(slog.LevelError, event.Ref.ClientOrderID, "unknown venue event kind", fmt.Errorf("trading: unknown venue event kind %q", event.Kind))
		return
	}
	coid := event.Ref.ClientOrderID
	if coid == "" {
		w.r.logger.WarnContext(context.WithoutCancel(w.r.ctx),
			"ignore venue event without client order id",
			"connection", w.connection.ExternalID,
			"venue_order_id", w.redactor.Replace(event.Ref.VenueOrderID))
		return
	}
	link, found, err := w.r.store.FindVenueOrderByClientID(w.r.ctx, w.connection.ExternalID, coid)
	if err != nil {
		w.pending[coid] = struct{}{}
		w.late[coid] = cmp.Or(event.Ref.VenueOrderID, w.late[coid])
		w.log(slog.LevelError, coid, "find stream venue order", err)
		return
	}
	if !found {
		w.releaseUnknownOrder(coid)
		w.log(slog.LevelDebug, coid, "ignore unknown client order id", nil)
		return
	}
	if link.VenueOrderID == "" {
		absent, err := w.r.store.ExecutionReportExists(w.r.ctx, absentReportID(coid))
		if err != nil || absent {
			w.late[coid] = cmp.Or(event.Ref.VenueOrderID, w.late[coid])
			w.finishAttempt(coid, errors.Join(err, w.reconcile(link)))
			return
		}
	}
	if event.Kind == EventOrder {
		w.trackReconcile(link)
		return
	}
	err = w.handleFill(link, event.Fill)
	if err != nil {
		w.finishAttempt(link.ClientOrderID, err)
	}
}

func (w *worker) handleFill(link domain.VenueOrder, fill Fill) error {
	detail, err := w.r.store.GetOrder(w.r.ctx, link.Order)
	if err != nil {
		return err
	}
	officerCum, err := cumulative(detail)
	if err != nil {
		return err
	}
	qty, venueCum, err := fillQuantities(fill)
	if err != nil {
		return err
	}
	if fill.VenueTradeID != "" {
		for _, trade := range detail.Trades {
			if trade.VenueTradeID != fill.VenueTradeID {
				continue
			}
			price, priceErr := positiveDecimal(trade.Price, "stored trade price")
			quantity, qtyErr := positiveDecimal(trade.Quantity, "stored trade quantity")
			incomingPrice, incomingErr := positiveDecimal(fill.Price, "fill price")
			if priceErr != nil || qtyErr != nil || incomingErr != nil || !price.Equal(incomingPrice) || !quantity.Equal(qty) {
				return fmt.Errorf("trading: booked venue trade changed: %w", domain.ErrUpstream)
			}
			return nil
		}
		if venueCum.LessThanOrEqual(officerCum) {
			w.trackReconcile(link)
			return nil
		}
	}
	if venueCum.LessThanOrEqual(officerCum) {
		return nil
	}
	if domain.OrderStatusTerminal(detail.Order.Status) {
		return fmt.Errorf("trading: venue cumulative qty %s exceeds Officer cumulative qty %s: %w",
			venueCum, officerCum, domain.ErrTerminalOrder)
	}
	if !venueCum.Sub(qty).Equal(officerCum) {
		w.trackReconcile(link)
		return nil
	}
	if err := w.applyFill(link, detail.Order, fill); err != nil {
		return err
	}
	if fill.Final {
		return w.releaseOrder(link)
	}
	return nil
}

func (w *worker) reconcileAll() {
	links, err := w.r.store.ListOpenVenueOrders(w.r.ctx, w.connection.ExternalID)
	w.reconcileAllPending = err != nil
	if err != nil {
		w.log(slog.LevelError, "", "list open venue orders", err)
		return
	}
	for _, link := range links {
		if w.r.ctx.Err() != nil {
			return
		}
		w.trackReconcile(link)
	}
}

func (w *worker) reconcileClientID(coid string) {
	link, found, err := w.r.store.FindVenueOrderByClientID(w.r.ctx, w.connection.ExternalID, coid)
	if err != nil {
		w.log(slog.LevelError, coid, "find pending venue order", err)
		return
	}
	if !found {
		w.releaseUnknownOrder(coid)
		return
	}
	w.trackReconcile(link)
}

func (w *worker) releaseUnknownOrder(coid string) {
	delete(w.pending, coid)
	delete(w.late, coid)
	if releaser, ok := w.connector.(orderReleaser); ok {
		releaser.ReleaseOrder(coid)
	}
}

func (w *worker) trackReconcile(link domain.VenueOrder) {
	w.finishAttempt(link.ClientOrderID, w.reconcile(link))
}

func (w *worker) finishAttempt(coid string, err error) {
	if errors.Is(err, domain.ErrTerminalOrder) {
		w.log(slog.LevelError, coid, "venue execution after Officer order finished", err)
		delete(w.pending, coid)
	} else if err != nil {
		w.pending[coid] = struct{}{}
		w.log(slog.LevelError, coid, "venue order remains pending", err)
	} else {
		delete(w.pending, coid)
	}
}

func validateSnapshot(snapshot Snapshot) (decimal.Decimal, error) {
	switch snapshot.Status {
	case VenueStatusOpen, VenueStatusFilled, VenueStatusCancelled, VenueStatusReplaced:
	default:
		return decimal.Zero, fmt.Errorf("trading: unknown snapshot status %q", snapshot.Status)
	}
	filled, err := parseVenueDecimal(snapshot.FilledQuantity, "snapshot filled quantity", false, false)
	if err != nil {
		return decimal.Zero, err
	}
	previous := decimal.Zero
	for i, fill := range snapshot.Fills {
		qty, cum, err := fillQuantities(fill)
		if err != nil {
			return decimal.Zero, err
		}
		if !cum.Equal(previous.Add(qty)) {
			return decimal.Zero, fmt.Errorf("trading: incomplete snapshot at fill %d: %w", i, domain.ErrUpstream)
		}
		if fill.Final && (i != len(snapshot.Fills)-1 || snapshot.Status != VenueStatusFilled) {
			return decimal.Zero, fmt.Errorf("trading: premature final fill in snapshot: %w", domain.ErrUpstream)
		}
		previous = cum
	}
	if !previous.Equal(filled) {
		return decimal.Zero, fmt.Errorf("trading: incomplete snapshot cumulative quantity: %w", domain.ErrUpstream)
	}
	return filled, nil
}

// releaseConfirmedOrder uses the terminal status already read by reconcile.
func (w *worker) releaseConfirmedOrder(link domain.VenueOrder) {
	if releaser, ok := w.connector.(orderReleaser); ok {
		releaser.ReleaseOrder(link.ClientOrderID)
	}
}

func (w *worker) lookup(link domain.VenueOrder, order domain.Order) (Snapshot, bool, error) {
	instrument, mapped, err := w.r.store.FindTradingInstrument(w.r.ctx, w.connection.ExternalID,
		order.BaseAsset, order.QuoteAsset)
	if err != nil {
		return Snapshot{}, false, err
	}
	ref := OrderRef{ClientOrderID: link.ClientOrderID, VenueOrderID: link.VenueOrderID,
		Side: order.Side, CreatedAt: link.CreatedAt}
	if mapped {
		ref.Symbol = instrument.ExternalSymbol
	}
	ctx, cancel := context.WithTimeout(w.r.ctx, connectorTimeout)
	defer cancel()
	return w.connector.Lookup(ctx, ref)
}

// stopForLateOrder stops the account when the venue has an order that Officer
// cancelled because the venue did not know it. Its reservation is released and
// a finished order takes no fills, so Officer's balances no longer match the
// venue's until an operator corrects them. Storing the venue order ID marks the
// order as handled.
func (w *worker) stopForLateOrder(link domain.VenueOrder, detail domain.OrderDetail) error {
	coid := link.ClientOrderID
	venueID, late := w.late[coid]
	if !late {
		return nil
	}
	absent, err := w.r.store.ExecutionReportExists(w.r.ctx, absentReportID(coid))
	if err != nil {
		return err
	}
	if !absent || link.VenueOrderID != "" {
		delete(w.late, coid)
		return nil
	}
	link.VenueOrderID = venueID
	snapshot, found, err := w.lookup(link, detail.Order)
	if venueID == "" {
		if err != nil {
			w.log(slog.LevelWarn, coid, "ask again after the next connection for an order the venue did not know", err)
			return nil
		}
		if !found {
			delete(w.late, coid)
			return nil
		}
		venueID = snapshot.VenueOrderID
	}
	if venueID == "" {
		return fmt.Errorf("trading: snapshot has no venue order id: %w", domain.ErrUpstream)
	}
	// A repeated attempt must not lose the order when the venue then shows none.
	w.late[coid] = venueID
	// The report alone proves that the order exists: without a readable state
	// the account stops too.
	state := "in an unknown state"
	if err == nil && found {
		filled, filledErr := validateSnapshot(snapshot)
		booked, bookedErr := cumulative(detail)
		if err := errors.Join(filledErr, bookedErr); err != nil {
			w.log(slog.LevelWarn, coid, "read the state of a late venue order", err)
		} else if snapshot.Status == VenueStatusOpen || snapshot.Status == VenueStatusReplaced || filled.GreaterThan(booked) {
			state = fmt.Sprintf("%s, %s filled there", snapshot.Status, filled)
		} else {
			state = ""
		}
	}
	if state != "" {
		// The label and the venue's ID may hold what a reason may not.
		reason := domain.NormalizeReason(w.redactor.Replace(fmt.Sprintf(
			"order %s reached %s after Officer cancelled it as unknown there: venue order %q is %s; "+
				"Officer holds neither its reservation nor its fills; check it at the venue, correct the balances, then unblock the account",
			link.Order, w.connection.Label, venueID, state,
		)))
		if err := w.r.block(context.WithoutCancel(w.r.ctx), detail.Order.Account, reason); err != nil {
			return fmt.Errorf("trading: stop account for a late venue order: %w", err)
		}
		w.r.logger.ErrorContext(context.WithoutCancel(w.r.ctx), "venue execution after Officer order finished",
			"connection", w.connection.ExternalID,
			"client_order_id", w.redactor.Replace(coid),
			"venue_order_id", w.redactor.Replace(venueID))
	}
	if err := w.r.store.SetVenueOrderID(w.r.ctx, link.Order, venueID); err != nil {
		return err
	}
	delete(w.late, coid)
	return nil
}

func (w *worker) reconcile(link domain.VenueOrder) error {
	ctx := w.r.ctx
	detail, err := w.r.store.GetOrder(ctx, link.Order)
	if err != nil {
		return err
	}
	if !link.SendAttempted {
		claimed, err := w.r.store.ExecutionReportExists(ctx, reportID(link.ClientOrderID, "claim"))
		if err != nil {
			return err
		}
		if !claimed {
			return w.r.store.DeleteVenueOrder(ctx, link.Order)
		}
		if err := eligible(detail, reportID(link.ClientOrderID, "claim")); err != nil {
			return w.r.store.DeleteVenueOrder(ctx, link.Order)
		}
		return w.cancelOrder(link, false)
	}
	if domain.OrderStatusTerminal(detail.Order.Status) {
		if err := w.stopForLateOrder(link, detail); err != nil {
			return err
		}
		w.releaseConfirmedOrder(link)
		return nil
	}
	delete(w.late, link.ClientOrderID)
	snapshot, found, err := w.lookup(link, detail.Order)
	if errors.Is(err, ErrOrderGone) {
		return w.cancelOrder(link, false)
	}
	if err != nil {
		return fmt.Errorf("trading: venue lookup: %w", err)
	}
	if !found {
		if link.VenueOrderID != "" {
			return fmt.Errorf("trading: acknowledged order missing at venue: %w", domain.ErrUpstream)
		}
		if time.Since(link.CreatedAt) <= missingOrderGrace {
			return fmt.Errorf("trading: unacknowledged order missing within send grace: %w", domain.ErrUpstream)
		}
		return w.cancelOrder(link, true)
	}
	if snapshot.VenueOrderID == "" {
		return fmt.Errorf("trading: snapshot has no venue order id: %w", domain.ErrUpstream)
	}
	if link.VenueOrderID == "" {
		if err := w.r.store.SetVenueOrderID(ctx, link.Order, snapshot.VenueOrderID); err != nil {
			return err
		}
		link.VenueOrderID = snapshot.VenueOrderID
	} else if link.VenueOrderID != snapshot.VenueOrderID {
		return fmt.Errorf("trading: snapshot venue order id changed: %w", domain.ErrUpstream)
	}
	venueCum, err := validateSnapshot(snapshot)
	if err != nil {
		return err
	}
	officerCum, err := cumulative(detail)
	if err != nil {
		return err
	}
	fills := snapshot.Fills
	identified := false
	for _, fill := range fills {
		identified = identified || fill.VenueTradeID != ""
	}
	for _, trade := range detail.Trades {
		identified = identified || trade.VenueTradeID != ""
	}
	if identified {
		byID := make(map[string]Fill, len(fills))
		for _, fill := range fills {
			if _, duplicate := byID[fill.VenueTradeID]; fill.VenueTradeID == "" || duplicate {
				return fmt.Errorf("trading: missing or duplicate venue trade id: %w", domain.ErrUpstream)
			}
			byID[fill.VenueTradeID] = fill
		}
		booked := make(map[string]bool, len(detail.Trades))
		for _, trade := range detail.Trades {
			fill, found := byID[trade.VenueTradeID]
			qty, qtyErr := positiveDecimal(trade.Quantity, "stored trade quantity")
			price, priceErr := positiveDecimal(trade.Price, "stored trade price")
			venueQty, venueQtyErr := positiveDecimal(fill.Quantity, "fill quantity")
			venuePrice, venuePriceErr := positiveDecimal(fill.Price, "fill price")
			if !found || booked[trade.VenueTradeID] || errors.Join(qtyErr, priceErr, venueQtyErr, venuePriceErr) != nil || !qty.Equal(venueQty) || !price.Equal(venuePrice) {
				return fmt.Errorf("trading: booked venue trade missing or changed: %w", domain.ErrUpstream)
			}
			booked[trade.VenueTradeID] = true
		}
		fills = make([]Fill, 0, len(byID)-len(booked))
		next := officerCum
		for _, fill := range snapshot.Fills {
			if booked[fill.VenueTradeID] {
				continue
			}
			qty, cum, err := fillQuantities(fill)
			if err != nil {
				return err
			}
			leaves, err := parseVenueDecimal(fill.LeavesQuantity, "fill leaves quantity", false, false)
			if err != nil {
				return err
			}
			next = next.Add(qty)
			fill.CumQuantity = next.String()
			fill.LeavesQuantity = leaves.Add(cum).Sub(next).String()
			fill.Final = snapshot.Fills[len(snapshot.Fills)-1].Final && next.Equal(venueCum)
			fills = append(fills, fill)
		}
	}
	for _, fill := range fills {
		qty, cum, err := fillQuantities(fill)
		if err != nil {
			return err
		}
		if cum.LessThanOrEqual(officerCum) {
			continue
		}
		if !cum.Sub(qty).Equal(officerCum) {
			return fmt.Errorf("trading: Officer cumulative does not match next venue fill: %w", domain.ErrUpstream)
		}
		if err := w.applyFill(link, detail.Order, fill); err != nil {
			return err
		}
		// Re-read even for ErrAlreadyExists: only persisted core trades count.
		detail, err = w.r.store.GetOrder(ctx, link.Order)
		if err != nil {
			return err
		}
		officerCum, err = cumulative(detail)
		if err != nil {
			return err
		}
		if !officerCum.Equal(cum) {
			return fmt.Errorf("trading: fill report did not advance Officer cumulative: %w", domain.ErrUpstream)
		}
	}
	if !officerCum.Equal(venueCum) {
		return fmt.Errorf("trading: terminal barrier cumulative mismatch: %w", domain.ErrUpstream)
	}
	switch snapshot.Status {
	case VenueStatusCancelled:
		return w.cancelOrder(link, false)
	case VenueStatusFilled:
		order, err := w.r.store.GetOrderState(ctx, link.Order)
		if err != nil {
			return err
		}
		if !domain.OrderStatusTerminal(order.Status) {
			return fmt.Errorf("trading: venue filled but Officer order is still open: %w", domain.ErrUpstream)
		}
		w.releaseConfirmedOrder(link)
		return nil
	case VenueStatusReplaced:
		w.log(slog.LevelError, link.ClientOrderID,
			"venue replaced order; Officer does not follow replacements; operator attention required",
			errors.New(snapshot.Reason))
	}
	return nil
}
