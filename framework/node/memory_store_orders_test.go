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

package node

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
)

func TestMemoryRealmListRowsRejectVenueFilter(t *testing.T) {
	r := &memoryRealm{}
	ctx := context.Background()
	for _, filter := range []store.VenueFilter{
		{Mode: store.VenueFilterAny},
		{Mode: store.VenueFilterNone},
		{Mode: store.VenueFilterConnection, ConnectionID: "connection"},
		{ConnectionID: "connection"},
	} {
		_, err := r.ListOrderRows(ctx, store.OrderListFilter{Venue: filter})
		if !errors.Is(err, domain.ErrNotImplemented) {
			t.Fatalf("ListOrderRows(%+v) error = %v, want ErrNotImplemented", filter, err)
		}
		_, err = r.ListTradeRows(ctx, store.TradeListFilter{Venue: filter})
		if !errors.Is(err, domain.ErrNotImplemented) {
			t.Fatalf("ListTradeRows(%+v) error = %v, want ErrNotImplemented", filter, err)
		}
		_, err = r.ListAccountRows(ctx, store.AccountListFilter{Venue: filter})
		if !errors.Is(err, domain.ErrNotImplemented) {
			t.Fatalf("ListAccountRows(%+v) error = %v, want ErrNotImplemented", filter, err)
		}
		_, err = r.ListGroupRows(ctx, store.GroupListFilter{Venue: filter})
		if !errors.Is(err, domain.ErrNotImplemented) {
			t.Fatalf("ListGroupRows(%+v) error = %v, want ErrNotImplemented", filter, err)
		}
	}
}

func (r *memoryRealm) CreateOrder(
	ctx context.Context, order domain.Order,
) (domain.Order, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.createOrderLocked(order)
}

func (r *memoryRealm) createOrderLocked(
	order domain.Order,
) (domain.Order, error) {
	if order.ExternalID.IsZero() {
		order.ExternalID = r.nextExternalID()
	} else if _, ok := r.orders[order.ExternalID]; ok {
		return domain.Order{}, domain.ErrAlreadyExists
	}
	if order.At.IsZero() {
		order.At = time.Now().UTC()
	}
	r.orders[order.ExternalID] = order
	return order, nil
}

func (r *memoryRealm) UpdateOrderStatus(
	_ context.Context, id domain.ExternalID, status domain.OrderStatus,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	order, ok := r.orders[id]
	if !ok {
		return domain.ErrNotFound
	}
	order.Status = status
	r.orders[id] = order
	return nil
}

func (r *memoryRealm) SetOrderLock(
	_ context.Context, id domain.ExternalID, lock []byte,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	order, ok := r.orders[id]
	if !ok {
		return domain.ErrNotFound
	}
	order.Lock = append([]byte(nil), lock...)
	r.orders[id] = order
	return nil
}

func (r *memoryRealm) PutEventAttestation(
	_ context.Context, eventID domain.ExternalID, att domain.EventAttestation,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	found := false
	for _, event := range r.events {
		if event.ExternalID == eventID {
			found = true
			break
		}
	}
	if !found {
		return nil
	}
	if _, ok := r.attestations[eventID]; !ok {
		r.attestations[eventID] = att
	}
	return nil
}

func (r *memoryRealm) GetOrderState(_ context.Context, id domain.ExternalID) (domain.Order, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.orderByID(id)
}

func (r *memoryRealm) GetOrderWithSubmitMode(_ context.Context, id domain.ExternalID) (domain.Order, string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	order, err := r.orderByID(id)
	if err != nil {
		return domain.Order{}, "", err
	}
	if order.DropCopy {
		return order, "", nil
	}
	for _, event := range r.events {
		if event.Order == id {
			att, ok := r.attestations[event.ExternalID]
			if ok && att.RequestType == domain.AttestationRequestSubmit {
				return order, att.Mode, nil
			}
		}
	}
	return order, "", nil
}

// The caller holds r.mu for the whole read.
func (r *memoryRealm) orderByID(id domain.ExternalID) (domain.Order, error) {
	order, ok := r.orders[id]
	if !ok {
		return domain.Order{}, domain.ErrNotFound
	}
	return order, nil
}

func (r *memoryRealm) GetOrder(
	_ context.Context, id domain.ExternalID,
) (domain.OrderDetail, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	order, err := r.orderByID(id)
	if err != nil {
		return domain.OrderDetail{}, err
	}
	detail := domain.OrderDetail{Order: order}
	if review, ok := r.orderReviews[id]; ok {
		detail.Review = &review
	}
	for _, event := range r.events {
		if event.Order == id {
			if att, ok := r.attestations[event.ExternalID]; ok {
				a := att
				event.Attestation = &a
			}
			detail.Events = append(detail.Events, event)
		}
	}
	for _, trade := range r.trades {
		if trade.Order == id {
			detail.Trades = append(detail.Trades, trade)
		}
	}
	return detail, nil
}

func (r *memoryRealm) ListOrders(
	ctx context.Context, account domain.AccountID, source domain.Source, n int,
) ([]domain.Order, error) {
	if n <= 0 {
		return []domain.Order{}, nil
	}
	all, err := r.ListAllOrders(ctx, account, source)
	if err != nil || len(all) <= n {
		return all, err
	}
	return all[:n], nil
}

func (r *memoryRealm) CountOrderAttempts(ctx context.Context, probe domain.OrderProbe, since, through time.Time, limit int) (int, error) {
	if limit < 1 {
		return 0, fmt.Errorf("count order attempts: limit must be positive")
	}
	all, err := r.ListAllOrders(ctx, probe.Account, "")
	if err != nil {
		return 0, err
	}
	count := 0
	for _, order := range all {
		if !order.DropCopy && order.At.After(since) && !order.At.After(through) &&
			order.BaseAsset == probe.BaseAsset && order.QuoteAsset == probe.QuoteAsset &&
			order.Side == probe.Side && order.AmountKind == probe.AmountKind &&
			store.CompareDecimalStrings(order.AmountValue, probe.AmountValue) == 0 &&
			store.CompareDecimalStrings(order.Price, probe.Price) == 0 {
			count++
			if count == limit {
				break
			}
		}
	}
	return count, nil
}

func (r *memoryRealm) ListOrderRows(
	ctx context.Context, filter store.OrderListFilter,
) (store.OrderListPage, error) {
	if err := memoryRestrictionSupported(filter.Restriction); err != nil {
		return store.OrderListPage{}, err
	}
	if filter.Venue != (store.VenueFilter{}) {
		return store.OrderListPage{}, fmt.Errorf(
			"memory store: venue filter is not supported: %w", domain.ErrNotImplemented)
	}
	all, err := r.ListAllOrders(ctx, filter.Account, filter.Source)
	if err != nil {
		return store.OrderListPage{}, err
	}
	orders := make([]domain.Order, 0, len(all))
	for _, order := range all {
		if !restrictionMatches(filter.Restriction, order.Account) ||
			!textMatches(filter.BaseAsset, order.BaseAsset) ||
			!textMatches(filter.QuoteAsset, order.QuoteAsset) {
			continue
		}
		if len(filter.Status) > 0 && !slices.Contains(filter.Status, order.Status) {
			continue
		}
		orders = append(orders, order)
	}
	rows := make([]store.OrderListRow, 0, len(orders))
	for _, order := range orders {
		rows = append(rows, store.OrderListRow{Order: order})
	}
	if filter.Page.Limit > 0 {
		start := min(max(filter.Page.Offset, 0), len(rows))
		end := min(start+filter.Page.Limit, len(rows))
		rows = rows[start:end]
	}
	return store.OrderListPage{Rows: rows, Total: len(orders)}, nil
}

func (r *memoryRealm) ListAllOrders(
	_ context.Context, account domain.AccountID, source domain.Source,
) ([]domain.Order, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []domain.Order
	for _, order := range r.orders {
		if account != "" && order.Account != account {
			continue
		}
		if source != "" && order.Source != source {
			continue
		}
		out = append(out, order)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out, nil
}

func (r *memoryRealm) CountOrders(
	_ context.Context, restriction domain.AccountRestriction,
) (int, error) {
	if err := memoryRestrictionSupported(restriction); err != nil {
		return 0, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := 0
	for _, order := range r.orders {
		if restrictionMatches(restriction, order.Account) {
			n++
		}
	}
	return n, nil
}

func (r *memoryRealm) CountActiveOrders(
	_ context.Context, restriction domain.AccountRestriction,
) (int, error) {
	if err := memoryRestrictionSupported(restriction); err != nil {
		return 0, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := 0
	for _, order := range r.orders {
		if !restrictionMatches(restriction, order.Account) {
			continue
		}
		switch order.Status {
		case domain.OrderStatusSubmitted,
			domain.OrderStatusAccepted,
			domain.OrderStatusCommitted,
			domain.OrderStatusPartiallyFilled:
			n++
		}
	}
	return n, nil
}

func (r *memoryRealm) CountOrdersSince(
	_ context.Context, since time.Time, restriction domain.AccountRestriction,
) (int, error) {
	if err := memoryRestrictionSupported(restriction); err != nil {
		return 0, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var n int
	for _, order := range r.orders {
		if restrictionMatches(restriction, order.Account) && !order.At.Before(since) {
			n++
		}
	}
	return n, nil
}

func (r *memoryRealm) ExecutionReportExists(
	_ context.Context, id domain.ExternalID,
) (bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.reports[id]
	return ok, nil
}

func (r *memoryRealm) RecordOrderSettlement(
	ctx context.Context, st domain.OrderSettlement,
) (domain.ExternalID, error) {
	return r.RecordOrderSettlementWithAttestation(ctx, st, nil)
}

func (r *memoryRealm) RecordOrderSettlementWithAttestation(
	ctx context.Context, st domain.OrderSettlement, attest store.EventAttestor,
) (domain.ExternalID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rollback := r.operationRollback()
	reportID, err := r.recordOrderSettlement(ctx, st, attest)
	if err != nil {
		rollback()
	}
	return reportID, err
}

// operationRollback captures exactly the state changed by a submission,
// settlement or adjustment. Callers hold mu through callbacks and rollback.
// Event, trade, history and audit slices are append-only in these operations.
func (r *memoryRealm) operationRollback() func() {
	nextID := r.nextID
	accounts, balances := maps.Clone(r.accounts), maps.Clone(r.balances)
	for k, b := range balances {
		b.ShortProceeds = slices.Clone(b.ShortProceeds)
		balances[k] = b
	}
	orders, reviews := maps.Clone(r.orders), maps.Clone(r.orderReviews)
	reports, attestations := maps.Clone(r.reports), maps.Clone(r.attestations)
	events, trades, adjustments, audit := r.events, r.trades, r.adjustments, r.audit
	return func() {
		r.nextID = nextID
		r.accounts, r.balances = accounts, balances
		r.orders, r.orderReviews = orders, reviews
		r.reports, r.attestations = reports, attestations
		r.events, r.trades, r.adjustments, r.audit = events, trades, adjustments, audit
	}
}

func (r *memoryRealm) recordOrderSettlement(
	ctx context.Context, st domain.OrderSettlement, attest store.EventAttestor,
) (domain.ExternalID, error) {
	if attest != nil && len(st.Events) == 0 {
		return "", fmt.Errorf(
			"store: settlement has no event to attest: %w", domain.ErrInvalid,
		)
	}
	var reportID domain.ExternalID
	if st.ReportID != nil {
		reportID = *st.ReportID
		if reportID.IsZero() {
			reportID = r.nextExternalID()
		}
		if _, exists := r.reports[reportID]; exists {
			return "", domain.ErrAlreadyExists
		}
	}
	if !st.Order.IsZero() {
		order, ok := r.orders[st.Order]
		if !ok {
			return "", domain.ErrNotFound
		}
		if len(st.AllowedFrom) > 0 && !slices.Contains(st.AllowedFrom, order.Status) {
			return "", domain.ErrConflict
		}
		order.Status = st.OrderStatus
		if st.SetLock {
			order.Lock = append([]byte(nil), st.Lock...)
		}
		if st.Leaves != "" {
			order.Leaves = st.Leaves
		}
		if st.ReservedQuantity != "" {
			order.ReservedQuantity = st.ReservedQuantity
		}
		r.orders[st.Order] = order
		if st.ClearReview {
			delete(r.orderReviews, st.Order)
		}
		if st.Review != nil {
			r.orderReviews[st.Order] = *st.Review
		}
	}
	if st.AccountPnl != "" || st.AccountPnlHaltReason != "" {
		account, ok := r.accounts[st.Account]
		if !ok {
			return "", domain.ErrNotFound
		}
		if st.AccountPnl != "" {
			account.Pnl = st.AccountPnl
			account.PnlHaltReason = st.AccountPnlHaltReason
		} else {
			account.PnlHaltReason = st.AccountPnlHaltReason
		}
		r.accounts[st.Account] = account
	}
	if err := r.settleBalances(st.Account, st.Balances, true); err != nil {
		return "", err
	}
	for _, block := range st.Blocks {
		account, ok := r.accounts[block.Account]
		if !ok {
			continue
		}
		if account.Blocked {
			continue
		}
		account.Blocked = true
		account.BlockReason = domain.NormalizeReason(block.Reason)
		account.BlockPolicy = block.Policy
		account.BlockCode = block.Code
		account.BlockDetails = block.Details
		r.accounts[block.Account] = account
	}
	for _, event := range st.Events {
		if !reportID.IsZero() && event.Payload.ExecutionReport != nil {
			request := *event.Payload.ExecutionReport
			request.ExternalID = reportID
			event.Payload.ExecutionReport = &request
		}
		if event.Order.IsZero() {
			event.Order = st.Order
		}
		if event.ExternalID.IsZero() {
			event.ExternalID = r.nextExternalID()
		}
		if event.At.IsZero() {
			event.At = time.Now().UTC()
		}
		if err := r.attestEventLocked(ctx, event, attest); err != nil {
			return "", err
		}
		r.events = append(r.events, event)
	}
	if st.Trade != nil {
		trade := *st.Trade
		if trade.ExternalID.IsZero() {
			trade.ExternalID = r.nextExternalID()
		}
		if trade.At.IsZero() {
			trade.At = time.Now().UTC()
		}
		r.trades = append(r.trades, trade)
	}
	if st.ReportID != nil {
		r.reports[reportID] = st.Order
		*st.ReportID = reportID
	}
	return reportID, nil
}

func (r *memoryRealm) RecordOrderSubmission(
	ctx context.Context,
	o domain.Order,
	submitted domain.OrderEvent,
	apply func(domain.Order) (domain.OrderSettlement, error),
) (domain.Order, error) {
	return r.recordOrderSubmission(ctx, o, submitted, apply, nil)
}

func (r *memoryRealm) RecordOrderSubmissionWithAttestation(
	ctx context.Context,
	o domain.Order,
	submitted domain.OrderEvent,
	apply func(domain.Order) (domain.OrderSettlement, error),
	attest store.EventAttestor,
) (domain.Order, error) {
	return r.recordOrderSubmission(ctx, o, submitted, apply, attest)
}

func (r *memoryRealm) recordOrderSubmission(
	ctx context.Context,
	o domain.Order,
	submitted domain.OrderEvent,
	apply func(domain.Order) (domain.OrderSettlement, error),
	attest store.EventAttestor,
) (domain.Order, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rollback := r.operationRollback()
	order, err := r.createOrderLocked(o)
	if err != nil {
		return domain.Order{}, err
	}
	if submitted.Order.IsZero() {
		submitted.Order = order.ExternalID
	}
	recordedSubmitted, err := r.appendOrderEventLocked(submitted)
	if err != nil {
		rollback()
		return domain.Order{}, err
	}

	settlement, err := apply(order)
	if err != nil {
		rollback()
		return domain.Order{}, err
	}
	// The submitted event is offered to attest only after apply has returned,
	// as the SQLite store does: the attestor is chosen while apply runs.
	err = r.attestEventLocked(ctx, recordedSubmitted, attest)
	if err != nil {
		rollback()
		return domain.Order{}, err
	}
	if settlement.Order.IsZero() {
		settlement.Order = order.ExternalID
	}
	if settlement.Account == "" {
		settlement.Account = order.Account
	}
	if _, err := r.recordOrderSettlement(ctx, settlement, attest); err != nil {
		rollback()
		return domain.Order{}, err
	}

	order.Status = settlement.OrderStatus
	if settlement.SetLock {
		order.Lock = append([]byte(nil), settlement.Lock...)
	}
	if settlement.Leaves != "" {
		order.Leaves = settlement.Leaves
	}
	if settlement.ReservedQuantity != "" {
		order.ReservedQuantity = settlement.ReservedQuantity
	}
	return order, nil
}

// attestEventLocked offers one recorded event to attest and stamps the returned
// attestation onto it, as the SQLite store does inside its transaction. The
// caller holds r.mu.
func (r *memoryRealm) attestEventLocked(
	ctx context.Context, event domain.OrderEvent, attest store.EventAttestor,
) error {
	if attest == nil {
		return nil
	}
	att, ok, err := attest(ctx, event)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf(
			"store: event %s has no attestation payload: %w",
			event.Type, domain.ErrInvalid,
		)
	}
	r.attestations[event.ExternalID] = att
	return nil
}

func (r *memoryRealm) AppendOrderEvent(
	ctx context.Context, event domain.OrderEvent,
) (domain.OrderEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.appendOrderEventLocked(event)
}

func (r *memoryRealm) appendOrderEventLocked(
	event domain.OrderEvent,
) (domain.OrderEvent, error) {
	if event.ExternalID.IsZero() {
		event.ExternalID = r.nextExternalID()
	}
	if event.At.IsZero() {
		event.At = time.Now().UTC()
	}
	r.events = append(r.events, event)
	return event, nil
}

func (r *memoryRealm) ListOrderEvents(
	_ context.Context, order domain.ExternalID,
) ([]domain.OrderEvent, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []domain.OrderEvent
	for _, event := range r.events {
		if event.Order == order {
			if att, ok := r.attestations[event.ExternalID]; ok {
				a := att
				event.Attestation = &a
			}
			out = append(out, event)
		}
	}
	return out, nil
}

// exportEvents returns every event with its 1:1 attestation folded in, so the
// portable archive carries attestations per-event.

func (r *memoryRealm) exportEvents() []domain.OrderEvent {
	out := make([]domain.OrderEvent, 0, len(r.events))
	for _, event := range r.events {
		if att, ok := r.attestations[event.ExternalID]; ok {
			a := att
			event.Attestation = &a
		}
		out = append(out, event)
	}
	return out
}

func (r *memoryRealm) CreateTrade(
	_ context.Context, trade domain.Trade,
) (domain.Trade, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if trade.ExternalID.IsZero() {
		trade.ExternalID = r.nextExternalID()
	}
	if trade.At.IsZero() {
		trade.At = time.Now().UTC()
	}
	r.trades = append(r.trades, trade)
	return trade, nil
}

func (r *memoryRealm) ListTrades(
	ctx context.Context, account domain.AccountID, source domain.Source, n int,
) ([]domain.Trade, error) {
	if n <= 0 {
		return []domain.Trade{}, nil
	}
	all, err := r.ListAllTrades(ctx, account, source)
	if err != nil || len(all) <= n {
		return all, err
	}
	return all[:n], nil
}

func (r *memoryRealm) ListAllTrades(
	_ context.Context, account domain.AccountID, source domain.Source,
) ([]domain.Trade, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []domain.Trade
	for _, trade := range r.trades {
		if account != "" && trade.Account != account {
			continue
		}
		if source != "" && trade.Source != source {
			continue
		}
		out = append(out, trade)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out, nil
}

func (r *memoryRealm) ListTradeRows(
	ctx context.Context, filter store.TradeListFilter,
) (store.TradeListPage, error) {
	if err := memoryRestrictionSupported(filter.Restriction); err != nil {
		return store.TradeListPage{}, err
	}
	if filter.Venue != (store.VenueFilter{}) {
		return store.TradeListPage{}, fmt.Errorf(
			"memory store: venue filter is not supported: %w", domain.ErrNotImplemented)
	}
	trades, err := r.ListAllTrades(ctx, "", "")
	if err != nil {
		return store.TradeListPage{}, err
	}
	out := make([]store.TradeListRow, 0, len(trades))
	for _, trade := range trades {
		if !filter.ExternalID.IsZero() && trade.ExternalID != filter.ExternalID {
			continue
		}
		if !restrictionMatches(filter.Restriction, trade.Account) ||
			!textMatches(filter.Account, trade.Account.String()) ||
			!textMatches(filter.BaseAsset, trade.BaseAsset) ||
			!textMatches(filter.QuoteAsset, trade.QuoteAsset) {
			continue
		}
		if filter.Side != nil && trade.Side != *filter.Side {
			continue
		}
		if filter.Source != "" && trade.Source != filter.Source {
			continue
		}
		out = append(out, store.TradeListRow{Trade: trade})
	}
	total := len(out)
	if filter.Page.Limit > 0 {
		start := min(max(filter.Page.Offset, 0), len(out))
		end := min(start+filter.Page.Limit, len(out))
		out = out[start:end]
	}
	return store.TradeListPage{Rows: out, Total: total}, nil
}

func TestMemoryRealmRecordOrderSubmissionWithAttestationStampsEveryEvent(
	t *testing.T,
) {
	t.Parallel()
	ctx := context.Background()
	realm := newMemoryStore("node.db").realm
	if _, err := realm.CreateAccount(ctx, domain.Account{Code: "acc-1"}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	var offered []domain.OrderEventType
	attest := func(
		_ context.Context, event domain.OrderEvent,
	) (domain.EventAttestation, bool, error) {
		if event.ExternalID.IsZero() {
			t.Fatalf("attestor offered %s without an external id", event.Type)
		}
		offered = append(offered, event.Type)
		return domain.EventAttestation{
			SignedEnvelope: "envelope-" + string(event.Type),
		}, true, nil
	}

	order, err := realm.RecordOrderSubmissionWithAttestation(
		ctx,
		domain.Order{Account: "acc-1", Status: domain.OrderStatusSubmitted},
		domain.OrderEvent{Type: domain.OrderEventSubmitted},
		func(persisted domain.Order) (domain.OrderSettlement, error) {
			return domain.OrderSettlement{
				Account:     "acc-1",
				Order:       persisted.ExternalID,
				OrderStatus: domain.OrderStatusCommitted,
				Events: []domain.OrderEvent{
					{Type: domain.OrderEventCommitted},
				},
			}, nil
		},
		attest,
	)
	if err != nil {
		t.Fatalf("RecordOrderSubmissionWithAttestation: %v", err)
	}
	if !slices.Equal(offered, []domain.OrderEventType{
		domain.OrderEventSubmitted, domain.OrderEventCommitted,
	}) {
		t.Fatalf("offered events = %v, want submitted then committed", offered)
	}
	detail, err := realm.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if len(detail.Events) != 2 {
		t.Fatalf("events = %+v, want submitted and committed", detail.Events)
	}
	for _, event := range detail.Events {
		if event.Attestation == nil ||
			event.Attestation.SignedEnvelope != "envelope-"+string(event.Type) {
			t.Fatalf(
				"event %s attestation = %+v, want its stamped envelope",
				event.Type, event.Attestation,
			)
		}
	}
}

func TestMemoryRealmRecordOrderSettlementWithAttestationRollsBackOnAttestorError(
	t *testing.T,
) {
	t.Parallel()
	ctx := context.Background()
	realm := newMemoryStore("node.db").realm
	if _, err := realm.CreateAccount(ctx, domain.Account{Code: "acc-1"}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order, err := realm.CreateOrder(ctx, domain.Order{
		Account: "acc-1", Status: domain.OrderStatusCommitted,
	})
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}
	attestErr := errors.New("attestation failed")

	_, err = realm.RecordOrderSettlementWithAttestation(
		ctx,
		domain.OrderSettlement{
			Account:     "acc-1",
			Order:       order.ExternalID,
			OrderStatus: domain.OrderStatusCancelled,
			Events:      []domain.OrderEvent{{Type: domain.OrderEventCancelled}},
		},
		func(context.Context, domain.OrderEvent) (domain.EventAttestation, bool, error) {
			return domain.EventAttestation{}, false, attestErr
		},
	)
	if !errors.Is(err, attestErr) {
		t.Fatalf("RecordOrderSettlementWithAttestation = %v, want attestor error", err)
	}
	after, err := realm.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if after.Order.Status != domain.OrderStatusCommitted || len(after.Events) != 0 {
		t.Fatalf("failed settlement mutated store: %+v", after)
	}
}

func decimalZeroOrEmpty(value string) bool {
	if value == "" {
		return true
	}
	parsed, err := domain.ParseEngineDecimal(value)
	return err == nil && parsed.IsZero()
}

func (r *memoryRealm) settleBalances(account domain.AccountID, balances []domain.BalanceSettlement, execution bool) error {
	if err := domain.ValidateProceedsChanges(balances); err != nil {
		return err
	}
	for _, balance := range balances {
		key := balanceKey(account, balance.Asset)
		current := r.balances[key]
		current.Account = account
		current.Asset = balance.Asset
		if current.Available == "" {
			current.Available = "0"
		}
		if current.Held == "" {
			current.Held = "0"
		}
		if balance.Outcome.BalanceResult != "" {
			current.Available = balance.Outcome.BalanceResult
		}
		if balance.Outcome.HeldResult != "" {
			current.Held = balance.Outcome.HeldResult
		}
		if balance.Outcome.IncomingResult != "" {
			current.Incoming = balance.Outcome.IncomingResult
		}
		if current.Incoming == "" {
			current.Incoming = "0"
		}
		if balance.Outcome.RealizedPnlResult != "" {
			current.RealizedPnl = balance.Outcome.RealizedPnlResult
			current.RealizedPnlHaltReason = ""
		}
		if balance.Outcome.RealizedPnlHaltReason != "" {
			current.RealizedPnlHaltReason = balance.Outcome.RealizedPnlHaltReason
		}
		if balance.Outcome.AverageEntryPrice != "" {
			current.AverageEntryPrice = balance.Outcome.AverageEntryPrice
		}
		dropped, err := balance.AverageDropped()
		if err != nil {
			return domain.Internal(err)
		}
		if dropped {
			current.AverageEntryPrice = ""
		}
		if execution && decimalZeroOrEmpty(current.Available) &&
			decimalZeroOrEmpty(current.Held) &&
			decimalZeroOrEmpty(current.Incoming) {
			// A closed position has no cost basis; realised PnL remains
			// independent.
			current.AverageEntryPrice = ""
		}
		for _, change := range balance.Outcome.ShortProceeds {
			if _, ok := r.assets[change.Currency]; !ok {
				return fmt.Errorf("unknown proceeds currency %q: %w", change.Currency, domain.ErrInvalid)
			}
			i, found := slices.BinarySearchFunc(current.ShortProceeds, change.Currency,
				func(p domain.ShortProceeds, code string) int { return compareStrings(p.Currency, code) })
			if decimalZeroOrEmpty(change.Absolute) {
				if found {
					current.ShortProceeds = slices.Delete(current.ShortProceeds, i, i+1)
				}
			} else if found {
				current.ShortProceeds[i].Amount = change.Absolute
				current.ShortProceeds[i].CostBasis = change.CostBasis
			} else {
				current.ShortProceeds = slices.Insert(current.ShortProceeds, i,
					domain.ShortProceeds{Currency: change.Currency, Amount: change.Absolute, CostBasis: change.CostBasis})
			}
		}
		current.UpdatedAt = time.Now().UTC()
		if len(current.ShortProceeds) == 0 &&
			decimalZeroOrEmpty(current.Available) && decimalZeroOrEmpty(current.Held) &&
			decimalZeroOrEmpty(current.Incoming) &&
			(current.RealizedPnlHaltReason != "" || decimalZeroOrEmpty(current.RealizedPnl)) &&
			decimalZeroOrEmpty(current.AverageEntryPrice) {
			delete(r.balances, key)
			continue
		}
		if current.RealizedPnlHaltReason != "" {
			current.RealizedPnl = ""
		}
		r.balances[key] = current
	}
	return nil
}
