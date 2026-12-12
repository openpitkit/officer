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
	"math"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/health"
	"go.openpit.dev/officer/framework/marketdata"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
)

// ExecutionProvider executes paper and live orders locally through the report sink.
func ExecutionProvider() fwtrading.Provider {
	const name = "execution"
	return fwtrading.Provider{
		Type: name, Title: "Execution", ExecutionPolicy: true, VolumeOrders: true, LiveOnly: false,
		Build: func(ctx fwtrading.BuildContext) (fwtrading.Connector, error) {
			ctx.Connection.Provider = name
			return newTestConnector(ctx, time.Now)
		},
	}
}

type testEntry struct {
	order      fwtrading.Order
	quantity   param.Quantity
	volume     param.Volume
	price      param.Price
	policy     domain.TestExecutionPolicyState
	base       domain.EngineAssetID
	quote      domain.EngineAssetID
	snapshot   fwtrading.Snapshot
	refusal    *fwtrading.TestExecutionRefusal
	ordinal    uint64
	ruleIndex  int
	state      string
	acceptedAt time.Time
	deadline   time.Time
	stopTimer  func() bool
}

type testConnector struct {
	mu              sync.Mutex
	connection      domain.TradingConnection
	quotes          fwtrading.QuoteSource
	store           fwtrading.TestExecutionStore
	now             func() time.Time
	schedule        func(context.Context, time.Time, func(time.Time)) (func() bool, error)
	ctx             context.Context
	handlers        sync.WaitGroup
	reportStatus    health.StatusReporter
	reportDiag      health.DiagnosticReporter
	book            map[string]*testEntry
	closed          bool
	cancel          context.CancelFunc
	done            chan struct{}
	wake            chan struct{}
	events          []fwtrading.Event
	currentRevision uint64
	ordinal         uint64
}

func newTestConnector(ctx fwtrading.BuildContext, now func() time.Time) (fwtrading.Connector, error) {
	name := ctx.Connection.Provider
	if name == "" {
		return nil, fmt.Errorf("trading provider name is required")
	}
	if ctx.Quotes == nil || ctx.Store == nil {
		return nil, fmt.Errorf("%s: Quotes and Store are required", name)
	}
	var credentials map[string]json.RawMessage
	if err := json.Unmarshal([]byte(ctx.Connection.Credentials), &credentials); err != nil || credentials == nil {
		return nil, domain.NewValidationError("/credentials", "type", name+" credentials must be an empty object")
	}
	for key := range credentials {
		key = strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
		return nil, domain.NewValidationError("/credentials/"+key, "forbidden", name+" credentials must be empty")
	}
	return &testConnector{
		connection: ctx.Connection, quotes: ctx.Quotes, store: ctx.Store,
		now: now, schedule: ctx.Schedule, book: make(map[string]*testEntry), wake: make(chan struct{}, 1),
	}, nil
}

func (c *testConnector) providerTitle() string {
	name := c.connection.Provider
	return strings.ToUpper(name[:1]) + name[1:]
}

func (c *testConnector) CheckAccount(ctx context.Context) (fwtrading.AccountInfo, error) {
	if err := ctx.Err(); err != nil {
		return fwtrading.AccountInfo{}, err
	}
	id, err := domain.NewExternalID()
	if err != nil {
		return fwtrading.AccountInfo{}, err
	}
	return fwtrading.AccountInfo{Identity: c.connection.Provider + ":" + id.String()}, nil
}

func (c *testConnector) resolveAssets(ctx context.Context, entry *testEntry) error {
	for _, asset := range []struct {
		code string
		id   *domain.EngineAssetID
	}{{entry.order.BaseAsset, &entry.base}, {entry.order.QuoteAsset, &entry.quote}} {
		value, found, err := c.store.GetAsset(ctx, asset.code)
		if err != nil {
			return err
		}
		if !found || value.EngineAssetID == 0 {
			return &fwtrading.TestExecutionRefusal{Code: c.connection.Provider + "_quote_invalid", Message: c.providerTitle() + " asset identity is missing: " + asset.code}
		} else {
			*asset.id = value.EngineAssetID
		}
	}
	return nil
}

func (c *testConnector) PreCheck(ctx context.Context, order fwtrading.Order) error {
	if err := c.validateOrder(ctx, order); err != nil {
		return err
	}
	if order.AmountKind != domain.OrderAmountKindVolume || order.LimitPrice != "" {
		return nil
	}
	// An immediate market volume cannot be sized without the execution side.
	// Send takes a fresh snapshot and remains the only writer to the book.
	policy, err := c.store.GetTestExecutionPolicy(ctx, c.connection.ExternalID)
	if err != nil {
		return err
	}
	for i, rule := range policy.Policy.Rules {
		if !rule.Mask.Matches(order.BaseAsset, order.QuoteAsset) {
			continue
		}
		if rule.Mode == "rest" {
			return nil
		}
		entry := &testEntry{order: order}
		if err := c.resolveAssets(ctx, entry); err != nil {
			return err
		}
		var code, message string
		if entry.volume, err = parseTestVolume(order.Quantity); err != nil {
			code, message = c.connection.Provider+"_volume_quantity_invalid", c.providerTitle()+" order volume is invalid: "+err.Error()
		} else {
			_, code, message = c.executionTerms(entry, rule.PriceVariant)
		}
		if code != "" {
			return &fwtrading.TestExecutionRefusal{Code: code, Message: message, BaseAsset: order.BaseAsset, QuoteAsset: order.QuoteAsset, RuleIndexes: []int{i}}
		}
		return nil
	}
	return nil
}

func (c *testConnector) validateOrder(ctx context.Context, order fwtrading.Order) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := c.connection.Provider
	if order.AmountKind != domain.OrderAmountKindQuantity && order.AmountKind != domain.OrderAmountKindVolume {
		message := name + " requires quantity or volume orders"
		return fmt.Errorf("%w: %w", fwtrading.ErrUnsupported, domain.NewValidationError("/amountKind", "enum", message))
	}
	route, ok := decodeRoute[json.RawMessage](order.Route)
	if !ok {
		return domain.NewValidationError("/destination/route", "type", name+" route must be an empty object")
	}
	if len(route) != 0 {
		return domain.NewValidationError("/destination/route", "forbidden", name+" route must be empty")
	}
	return nil
}

func (c *testConnector) Send(ctx context.Context, order fwtrading.Order) (fwtrading.Ack, error) {
	name, title := c.connection.Provider, c.providerTitle()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return fwtrading.Ack{}, fmt.Errorf("%s: connector closed: %w", name, domain.ErrConflict)
	}
	if entry, ok := c.book[order.ClientOrderID]; ok {
		if entry.order != order {
			return fwtrading.Ack{}, fmt.Errorf("%s: client order id has different content: %w", name, domain.ErrConflict)
		}
		return testEntryResult(entry)
	}
	if err := c.validateOrder(ctx, order); err != nil {
		return fwtrading.Ack{}, err
	}
	if order.ClientOrderID == "" {
		return fwtrading.Ack{}, fmt.Errorf("%s: client order id required", name)
	}
	policy, err := c.store.GetTestExecutionPolicy(ctx, c.connection.ExternalID)
	if err != nil {
		return fwtrading.Ack{}, err
	}
	policy.Policy.Rules = slices.Clone(policy.Policy.Rules)
	indexes := []int{}
	for i, rule := range policy.Policy.Rules {
		if rule.CommissionPercent != nil {
			value := *rule.CommissionPercent
			policy.Policy.Rules[i].CommissionPercent = &value
		}
		if rule.Fills != nil {
			value := *rule.Fills
			policy.Policy.Rules[i].Fills = &value
		}
		if rule.Wait != nil {
			wait := *rule.Wait
			if wait.Seconds != nil {
				seconds := *wait.Seconds
				wait.Seconds = &seconds
			}
			policy.Policy.Rules[i].Wait = &wait
		}
		if len(indexes) == 0 && rule.Mask.Matches(order.BaseAsset, order.QuoteAsset) {
			indexes = append(indexes, i)
		}
	}
	entry := &testEntry{order: order, policy: policy, state: "open", snapshot: fwtrading.Snapshot{
		VenueOrderID: name + ":" + c.connection.ExternalID.String() + ":" + order.ClientOrderID,
		Status:       fwtrading.VenueStatusOpen, FilledQuantity: "0",
	}}
	refuse := func(code, message string) {
		entry.refusal = &fwtrading.TestExecutionRefusal{Code: code,
			BaseAsset: order.BaseAsset, QuoteAsset: order.QuoteAsset,
			RuleIndexes: indexes, Message: message}
		entry.snapshot.Status = fwtrading.VenueStatusCancelled
		entry.snapshot.Reason = message
		entry.state = "terminal"
	}
	if err := c.resolveAssets(ctx, entry); err != nil {
		var missing *fwtrading.TestExecutionRefusal
		if !errors.As(err, &missing) {
			return fwtrading.Ack{}, err
		}
		refuse(missing.Code, missing.Message)
	}
	if len(indexes) == 0 {
		refuse(name+"_policy_no_match", "Unknown "+name+" symbol: "+order.BaseAsset+"/"+order.QuoteAsset)
	}
	if entry.refusal == nil {
		if order.AmountKind == domain.OrderAmountKindVolume {
			if entry.volume, err = parseTestVolume(order.Quantity); err != nil {
				refuse(name+"_volume_quantity_invalid", title+" order volume is invalid: "+err.Error())
			}
		} else {
			if err = domain.ValidateDecimalText(order.Quantity); err == nil {
				entry.quantity, err = param.NewQuantityFromString(order.Quantity)
			}
			if err != nil {
				refuse(name+"_quantity_invalid", title+" quantity is invalid: "+err.Error())
			}
		}
	}
	counted := entry.refusal == nil && len(indexes) == 1 && policy.Policy.Rules[indexes[0]].Mode == "reject_even"
	if len(indexes) == 1 {
		entry.ruleIndex = indexes[0]
	}
	entry.acceptedAt = c.now()
	if entry.refusal == nil {
		rule := policy.Policy.Rules[entry.ruleIndex]
		if rule.Mode == "rest" && rule.Wait.Kind == "finite" {
			if c.ctx == nil || c.schedule == nil {
				return fwtrading.Ack{}, fmt.Errorf("%s: finite rest requires Subscribe and the host scheduler: %w", name, domain.ErrConflict)
			}
			duration := time.Duration(*rule.Wait.Seconds) * time.Second
			entry.deadline = entry.acceptedAt.Add(duration)
			if !entry.deadline.After(entry.acceptedAt) || entry.deadline.Sub(entry.acceptedAt) != duration {
				refuse(name+"_deadline_overflow", title+" rest deadline overflow")
			}
		}
	}
	if counted {
		if c.currentRevision == policy.Revision {
			if c.ordinal == math.MaxUint64 {
				counted = false
				refuse(name+"_policy_ordinal_overflow", title+" policy order counter overflow")
			} else {
				entry.ordinal = c.ordinal + 1
			}
		} else {
			entry.ordinal = 1
		}
		if counted && entry.ordinal%2 == 0 {
			refuse(name+"_policy_even_rejected", title+" policy rejected every second order")
		}
	}
	// This check and acceptance share the book mutex with Lookup and Close.
	// After acceptance the saved outcome wins over a concurrent cancellation.
	if err := ctx.Err(); err != nil {
		return fwtrading.Ack{}, err
	}
	if c.ctx != nil && c.ctx.Err() != nil {
		return fwtrading.Ack{}, c.ctx.Err()
	}
	c.book[order.ClientOrderID] = entry
	if counted {
		c.currentRevision, c.ordinal = policy.Revision, entry.ordinal
	}
	if entry.refusal == nil {
		rule := policy.Policy.Rules[indexes[0]]
		if rule.Mode == "rest" {
			if rule.Wait.Kind == "finite" {
				if err := c.armRest(entry); err != nil {
					delete(c.book, order.ClientOrderID)
					return fwtrading.Ack{}, fmt.Errorf("%s: schedule execution: %w: %w", name, err, fwtrading.ErrRejected)
				}
			}
			return testEntryResult(entry)
		}
		entry.state = "completing"
		price, code, message := c.executionTerms(entry, rule.PriceVariant)
		if code != "" {
			refuse(code, message)
		} else {
			raw := entry.fillQuantity()
			fills := []fwtrading.Fill{{Quantity: raw,
				CumQuantity: raw, LeavesQuantity: "0", Final: true}}
			if rule.Mode == "split" {
				fills, err = entry.split(*rule.Fills)
				if err != nil {
					refuse(name+"_split_unrepresentable", title+" split is unrepresentable: "+err.Error())
				}
				raw = entry.fillQuantity()
			}
			if entry.refusal == nil {
				at := c.now()
				for i := range fills {
					fills[i].Price, fills[i].At = price, at
					if err := entry.setCommission(&fills[i]); err != nil {
						refuse(name+"_quantity_invalid", title+" commission cannot be calculated: "+err.Error())
						break
					}
				}
			}
			if entry.refusal == nil {
				entry.snapshot.Status = fwtrading.VenueStatusFilled
				entry.snapshot.FilledQuantity = raw
				entry.snapshot.Fills = fills
				entry.state = "terminal"
			}
		}
	}
	if c.cancel != nil {
		c.events = append(c.events, fwtrading.Event{Kind: fwtrading.EventOrder,
			Ref: fwtrading.OrderRef{ClientOrderID: order.ClientOrderID, VenueOrderID: entry.snapshot.VenueOrderID}})
		c.notify()
	}
	return testEntryResult(entry)
}

func (entry *testEntry) setCommission(fill *fwtrading.Fill) error {
	percent := entry.policy.Policy.Rules[entry.ruleIndex].CommissionPercent
	if percent == nil {
		return nil
	}
	value, err := domain.ParseEngineDecimal(*percent)
	if err != nil {
		return err
	}
	if value.IsZero() {
		return nil
	}
	rate, err := param.NewPriceFromDecimal(value.Shift(-2))
	if err != nil {
		return err
	}
	if err := domain.ValidateDecimalText(fill.Quantity); err != nil {
		return err
	}
	quantity, err := param.NewQuantityFromString(fill.Quantity)
	if err != nil {
		return err
	}
	cost, err := entry.price.CalculateVolume(quantity)
	if err != nil {
		return err
	}
	volume, err := param.NewQuantityFromDecimal(cost.Decimal())
	if err != nil {
		return err
	}
	amount, err := rate.CalculateVolume(volume)
	if err != nil {
		return err
	}
	if !amount.Decimal().IsZero() {
		fill.Commission = &domain.Commission{Amount: amount.String(), Currency: entry.order.QuoteAsset}
		fill.CommissionLeg = fwtrading.CommissionLegQuote
	}
	return nil
}

// Quantity orders retain their submitted scale for split granularity.
func (entry *testEntry) fillQuantity() string {
	if entry.order.AmountKind == domain.OrderAmountKindVolume {
		return entry.quantity.String()
	}
	return entry.order.Quantity
}

// testVolumeQuantity sizes a fill whose exact cost never exceeds the volume.
func testVolumeQuantity(volume param.Volume, price param.Price) (param.Quantity, error) {
	if price.IsZero() {
		return param.Quantity{}, fmt.Errorf("execution price is zero")
	}
	quantity, err := volume.CalculateQuantity(price)
	if err != nil {
		return param.Quantity{}, err
	}
	// The SDK rounds the quotient to the nearest value, so it can cost more.
	if value := quantity.Decimal(); value.Mul(price.Decimal().Abs()).GreaterThan(volume.Decimal()) {
		quantity, err = testQuantityBelow(value)
		if err != nil {
			return param.Quantity{}, err
		}
	}
	if quantity.IsZero() {
		return param.Quantity{}, fmt.Errorf("volume is too small for the execution price")
	}
	return quantity, nil
}

// testQuantityBelow lowers a positive SDK quantity by one unit of the finest
// scale that still fits. The value's own scale always fits.
func testQuantityBelow(value decimal.Decimal) (param.Quantity, error) {
	const finest = 28
	for exponent := int32(-finest); ; exponent++ {
		lower, err := param.NewQuantityFromDecimal(value.Sub(decimal.New(1, exponent)))
		if err == nil || exponent >= value.Exponent() {
			return lower, err
		}
	}
}

// split plans the fills. Settlement rounds each cost and each budget left, so
// the last fill of a volume order takes no more than the budget left affords.
func (entry *testEntry) split(n int) ([]fwtrading.Fill, error) {
	fills, err := testSplit(entry.fillQuantity(), entry.quantity, n)
	if err != nil || entry.order.AmountKind != domain.OrderAmountKindVolume {
		return fills, err
	}
	budget, last := entry.volume, &fills[n-1]
	for _, fill := range fills[:n-1] {
		value, err := domain.ParseEngineDecimal(fill.Quantity)
		if err != nil {
			return nil, err
		}
		quantity, err := param.NewQuantityFromDecimal(value)
		if err != nil {
			return nil, err
		}
		var over bool
		budget, _, over, err = engine.SpendVolume(budget, model.NewExecutionReportTrade(entry.price, quantity))
		if err != nil {
			return nil, err
		}
		if over {
			return nil, fmt.Errorf("fills cost more than the volume")
		}
	}
	affordable, err := testVolumeQuantity(budget, entry.price)
	if err != nil {
		return nil, err
	}
	planned, err := domain.ParseEngineDecimal(last.Quantity)
	if err != nil {
		return nil, err
	}
	scale := -planned.Exponent()
	quantity := affordable.Decimal().Truncate(scale)
	short := planned.Sub(quantity)
	if !short.IsPositive() {
		return fills, nil
	}
	if !quantity.IsPositive() {
		return nil, fmt.Errorf("last fill has no volume left")
	}
	entry.quantity, err = param.NewQuantityFromDecimal(entry.quantity.Decimal().Sub(short))
	if err != nil {
		return nil, err
	}
	for i := range fills[:n-1] {
		leaves, err := domain.ParseEngineDecimal(fills[i].LeavesQuantity)
		if err != nil {
			return nil, err
		}
		fills[i].LeavesQuantity = leaves.Sub(short).StringFixed(scale)
	}
	last.Quantity = quantity.StringFixed(scale)
	last.CumQuantity = entry.quantity.Decimal().StringFixed(scale)
	return fills, nil
}

func testSplit(raw string, quantity param.Quantity, n int) ([]fwtrading.Fill, error) {
	value, err := domain.ParseEngineDecimal(raw)
	if err != nil {
		return nil, err
	}
	if !value.Equal(quantity.Decimal()) || !value.IsPositive() {
		return nil, fmt.Errorf("quantity does not exactly match its decimal input")
	}
	if n != 2 && n != 3 {
		return nil, fmt.Errorf("fill count must be 2 or 3")
	}
	exponent := value.Exponent()
	units := value.Coefficient()
	if exponent > 0 {
		units.Mul(units, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exponent)), nil))
		exponent = 0
	}
	divisor := big.NewInt(int64(n))
	if units.Cmp(divisor) < 0 {
		return nil, fmt.Errorf("quantity has fewer units than fills")
	}
	base, remainder := new(big.Int), new(big.Int)
	base.QuoRem(units, divisor, remainder)
	unit := decimal.New(1, exponent)
	sum, err := quantity.CheckedSub(quantity)
	if err != nil {
		return nil, err
	}
	fills := make([]fwtrading.Fill, n)
	for i := range fills {
		coefficient := new(big.Int).Set(base)
		if int64(i) < remainder.Int64() {
			coefficient.Add(coefficient, big.NewInt(1))
		}
		chunk, err := param.NewQuantityFromDecimal(decimal.NewFromBigInt(coefficient, exponent))
		if err != nil {
			return nil, err
		}
		chunkValue := chunk.Decimal()
		if !chunkValue.IsPositive() || !chunkValue.Mod(unit).IsZero() {
			return nil, fmt.Errorf("fill is not a positive multiple of the input unit")
		}
		sum, err = sum.CheckedAdd(chunk)
		if err != nil {
			return nil, err
		}
		leaves, err := quantity.CheckedSub(sum)
		if err != nil {
			return nil, err
		}
		if i < n-1 && !leaves.Decimal().IsPositive() {
			return nil, fmt.Errorf("partial fill has no positive leaves")
		}
		leavesText := leaves.Decimal().StringFixed(-exponent)
		if i == n-1 {
			leavesText = "0"
		}
		fills[i] = fwtrading.Fill{Quantity: chunkValue.StringFixed(-exponent),
			CumQuantity:    sum.Decimal().StringFixed(-exponent),
			LeavesQuantity: leavesText, Final: i == n-1}
	}
	if !sum.Decimal().Equal(quantity.Decimal()) {
		return nil, fmt.Errorf("fill sum does not equal quantity")
	}
	return fills, nil
}

func testEntryResult(entry *testEntry) (fwtrading.Ack, error) {
	if entry.refusal != nil {
		refusal := *entry.refusal
		refusal.RuleIndexes = slices.Clone(refusal.RuleIndexes)
		return fwtrading.Ack{}, &refusal
	}
	return fwtrading.Ack{VenueOrderID: entry.snapshot.VenueOrderID}, nil
}

func (c *testConnector) armRest(entry *testEntry) error {
	stop, err := c.schedule(c.ctx, entry.deadline, func(now time.Time) {
		c.mu.Lock()
		if c.closed || c.ctx.Err() != nil || c.book[entry.order.ClientOrderID] != entry || entry.state != "open" {
			c.mu.Unlock()
			return
		}
		c.handlers.Add(1)
		defer c.handlers.Done()
		entry.state = "completing"
		c.stopRest(entry)
		c.mu.Unlock()

		rule := entry.policy.Policy.Rules[entry.ruleIndex]
		price, code, message := c.executionTerms(entry, rule.PriceVariant)
		raw := entry.fillQuantity()
		fill := fwtrading.Fill{Price: price, At: now,
			Quantity: raw, CumQuantity: raw, LeavesQuantity: "0", Final: true}
		if code == "" {
			if err := entry.setCommission(&fill); err != nil {
				code = c.connection.Provider + "_quantity_invalid"
				message = c.providerTitle() + " commission cannot be calculated: " + err.Error()
			}
		}
		c.mu.Lock()
		if c.closed || c.ctx.Err() != nil || c.book[entry.order.ClientOrderID] != entry || entry.state != "completing" {
			c.mu.Unlock()
			return
		}
		entry.state = "terminal"
		if code != "" {
			entry.snapshot.Status = fwtrading.VenueStatusCancelled
			entry.snapshot.Reason = message
		} else {
			entry.snapshot.Status = fwtrading.VenueStatusFilled
			entry.snapshot.FilledQuantity = raw
			entry.snapshot.Fills = []fwtrading.Fill{fill}
		}
		report := c.reportDiag
		c.mu.Unlock()
		if code != "" && report != nil {
			report(health.Diagnostic{At: now.UTC(), Level: health.DiagWarn, Kind: health.DiagKindProvider,
				Code: code, Title: c.providerTitle() + " order cancelled", Detail: message,
				Instrument: entry.order.BaseAsset + "/" + entry.order.QuoteAsset})
		}
		c.mu.Lock()
		if !c.closed && c.ctx.Err() == nil {
			c.events = append(c.events, fwtrading.Event{Kind: fwtrading.EventOrder,
				Ref: fwtrading.OrderRef{ClientOrderID: entry.order.ClientOrderID, VenueOrderID: entry.snapshot.VenueOrderID}})
			c.notify()
		}
		c.mu.Unlock()
	})
	if err != nil {
		return err
	}
	entry.stopTimer = stop
	return nil
}

func (c *testConnector) stopRest(entry *testEntry) {
	if entry.stopTimer != nil {
		entry.stopTimer()
		entry.stopTimer = nil
	}
}

func (c *testConnector) executionPrice(entry *testEntry, variant domain.TestPriceVariant) (string, string, string) {
	name, title := c.connection.Provider, c.providerTitle()
	price := entry.order.LimitPrice
	if price == "" {
		snapshots := c.quotes.QuoteSnapshots()
		var candidates []marketdata.QuoteSnapshot
		inverse := false
		for _, snapshot := range snapshots {
			if snapshot.BaseAssetID == entry.base && snapshot.QuoteAssetID == entry.quote {
				candidates = append(candidates, snapshot)
			}
		}
		if len(candidates) == 0 {
			inverse = true
			for _, snapshot := range snapshots {
				if snapshot.BaseAssetID == entry.quote && snapshot.QuoteAssetID == entry.base {
					candidates = append(candidates, snapshot)
				}
			}
		}
		if len(candidates) == 0 {
			return "", name + "_quote_missing", title + " quote is missing"
		}
		if len(candidates) > 1 {
			sources := make([]string, 0, len(candidates))
			for _, candidate := range candidates {
				sources = append(sources, candidate.Instance.String()+"/"+candidate.ExternalSymbol)
			}
			return "", name + "_quote_ambiguous", title + " quote is ambiguous: " + strings.Join(sources, ", ")
		}
		selected := candidates[0]
		quote := selected.MarketDataQuote
		if quote.AsOf.IsZero() {
			return "", name + "_quote_invalid", title + " quote has no source timestamp"
		}
		if marketdata.QuoteStale(quote.AsOf, c.now()) {
			return "", name + "_quote_stale", title + " quote is stale"
		}
		if inverse {
			var ok bool
			quote, ok = marketdata.InverseQuote(quote, domain.MarketDataInstrument{
				BaseAssetID: selected.BaseAssetID, QuoteAssetID: selected.QuoteAssetID})
			if !ok {
				return "", name + "_quote_invalid", title + " inverse quote is invalid"
			}
		}
		bid := entry.order.Side == domain.OrderSideSell
		if variant == "best" {
			bid = !bid
		}
		side := "ask"
		price = quote.Ask
		if bid {
			side, price = "bid", quote.Bid
		}
		if price == "" {
			return "", name + "_quote_side_missing", fmt.Sprintf("%s quote for %s/%s has no %s: %s/%s",
				title, entry.order.BaseAsset, entry.order.QuoteAsset, side, quote.Instance, quote.ExternalSymbol)
		}
	}
	return price, "", ""
}

func parseTestVolume(raw string) (param.Volume, error) {
	if err := domain.ValidateDecimalText(raw); err != nil {
		return param.Volume{}, err
	}
	return param.NewVolumeFromString(raw)
}

func (c *testConnector) executionTerms(entry *testEntry, variant domain.TestPriceVariant) (string, string, string) {
	price, code, message := c.executionPrice(entry, variant)
	if code != "" {
		return "", code, message
	}
	name, title := c.connection.Provider, c.providerTitle()
	err := domain.ValidateDecimalText(price)
	if err == nil {
		entry.price, err = param.NewPriceFromString(price)
	}
	if err != nil {
		return "", name + "_quote_invalid", title + " price is invalid: " + err.Error()
	}
	if entry.order.AmountKind == domain.OrderAmountKindVolume {
		entry.quantity, err = testVolumeQuantity(entry.volume, entry.price)
		if err != nil {
			return "", name + "_volume_quantity_invalid", title + " volume cannot be executed: " + err.Error()
		}
	}
	return price, "", ""
}

func (c *testConnector) Lookup(ctx context.Context, ref fwtrading.OrderRef) (fwtrading.Snapshot, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return fwtrading.Snapshot{}, false, err
	}
	entry, found := c.book[ref.ClientOrderID]
	if !found {
		return fwtrading.Snapshot{}, false, fwtrading.ErrOrderGone
	}
	snapshot := entry.snapshot
	snapshot.Fills = slices.Clone(snapshot.Fills)
	for i, fill := range snapshot.Fills {
		if fill.Commission != nil {
			commission := *fill.Commission
			snapshot.Fills[i].Commission = &commission
		}
	}
	return snapshot, true, nil
}

func (c *testConnector) ReleaseOrder(clientOrderID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.book[clientOrderID]; entry != nil {
		c.stopRest(entry)
	}
	delete(c.book, clientOrderID)
}

func (c *testConnector) notify() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *testConnector) Subscribe(ctx context.Context) (<-chan fwtrading.Event, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.cancel != nil {
		return nil, fmt.Errorf("%s: connector cannot subscribe: %w", c.connection.Provider, domain.ErrConflict)
	}
	ctx, c.cancel = context.WithCancel(ctx)
	c.ctx = ctx
	if c.reportStatus != nil {
		c.reportStatus(true, "")
	}
	c.done = make(chan struct{})
	out := make(chan fwtrading.Event)
	c.events = append(c.events, fwtrading.Event{Kind: fwtrading.EventConnected})
	c.notify()
	go func() {
		defer func() {
			c.awaitInFlightSend()
			c.handlers.Wait()
			close(out)
			close(c.done)
		}()
		for {
			c.mu.Lock()
			var event fwtrading.Event
			hasEvent := len(c.events) != 0
			if hasEvent {
				event = c.events[0]
				c.events[0] = fwtrading.Event{}
				c.events = c.events[1:]
			}
			c.mu.Unlock()
			if hasEvent {
				select {
				case out <- event:
				case <-ctx.Done():
					return
				}
			} else {
				select {
				case <-c.wake:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

// awaitInFlightSend returns once any critical section that was running when it
// was called has finished. Send arms a rest timer, and so calls handlers.Add,
// inside c.mu; waiting for the lock first guarantees no Add can race the
// handlers.Wait that follows, because a later Send sees the cancelled context
// and returns before arming one. The section is empty on purpose: the
// acquisition is the barrier.
func (c *testConnector) awaitInFlightSend() {
	c.mu.Lock()
	defer c.mu.Unlock()
}

func (c *testConnector) SetStatusReporter(report health.StatusReporter) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reportStatus = report
}

func (c *testConnector) SetDiagnosticReporter(report health.DiagnosticReporter) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reportDiag = report
}

func (c *testConnector) Close() {
	c.mu.Lock()
	c.closed = true
	if c.cancel != nil {
		c.cancel()
	}
	done := c.done
	for _, entry := range c.book {
		c.stopRest(entry)
	}
	clear(c.book)
	c.events = nil
	c.mu.Unlock()
	c.handlers.Wait()
	if done != nil {
		<-done
	}
}
