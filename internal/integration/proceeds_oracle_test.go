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

package integration_test

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	fw "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	aa "go.openpit.dev/openpit/accountadjustment"
	"go.openpit.dev/openpit/asyncengine"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pkg/optional"
	"go.openpit.dev/openpit/pretrade"
	"go.openpit.dev/openpit/reject"
)

func number(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	must(t, "parse decimal", err)
	return d
}

type proceedsIDs struct {
	accounts map[domain.AccountID]param.AccountID
	assets   map[string]param.Asset
	codes    map[string]string
}

func (ids proceedsIDs) decode(t *testing.T, a param.Asset) string {
	t.Helper()
	code, ok := ids.codes[a.String()]
	if !ok {
		t.Fatalf("unknown asset %s in %v", a, ids.codes)
	}
	return code
}

var rejectAsset = regexp.MustCompile(`\basset [^\s:,]+`)

func (ids proceedsIDs) rejects(t *testing.T, rs []reject.Reject) []reject.Reject {
	out := slices.Clone(rs)
	for i, r := range out {
		out[i].Details = rejectAsset.ReplaceAllStringFunc(r.Details, func(text string) string {
			code := ids.codes[strings.TrimPrefix(text, "asset ")]
			if code == "" {
				t.Fatalf("unresolved reject %+v in %v", r, ids.codes)
			}
			return "asset " + code
		})
	}
	return out
}

type bucketKey struct {
	account         domain.AccountID
	asset, currency string
}
type positionKey struct {
	account domain.AccountID
	asset   string
}
type movement struct{ delta, absolute string }
type changes struct {
	fields   map[string]movement
	proceeds map[bucketKey]movement
	costs    map[bucketKey]string
}

func amountChange(a aa.OutcomeAmount) movement {
	return movement{a.Delta.Decimal().String(), a.Absolute.Decimal().String()}
}

func pnlChange(t *testing.T, p aa.PnlOutcome) movement {
	if v, ok := p.Amount(); ok {
		return movement{v.Delta.Decimal().String(), v.Absolute.Decimal().String()}
	}
	if h, ok := p.HaltReason(); ok && h == model.PnlHaltReasonMissingFx {
		return movement{"", "missing_fx"}
	}
	t.Fatalf("unexpected P&L %+v", p)
	return movement{}
}

// A second proceeds currency can occupy a separate record of the same asset.
func (ids proceedsIDs) decodeRows(t *testing.T, account domain.AccountID, rows []aa.Outcome, pnls []aa.AccountPnlOutcome) changes {
	c := changes{map[string]movement{}, map[bucketKey]movement{}, map[bucketKey]string{}}
	put := func(key string, m movement) {
		if _, ok := c.fields[key]; ok {
			t.Fatalf("duplicate %s", key)
		}
		c.fields[key] = m
	}
	for _, row := range rows {
		e := row.Entry
		a := ids.decode(t, e.Asset)
		if v, ok := e.Balance.Get(); ok {
			put(a+"/available", amountChange(v))
		}
		if v, ok := e.Held.Get(); ok {
			put(a+"/held", amountChange(v))
		}
		if v, ok := e.Incoming.Get(); ok {
			put(a+"/incoming", amountChange(v))
		}
		if v, ok := e.AverageEntryPrice.Get(); ok {
			put(a+"/average", movement{"", v.Decimal().String()})
		}
		if v, ok := e.RealizedPnl.Get(); ok {
			put(a+"/pnl", pnlChange(t, v))
		}
		if v, ok := e.ShortProceeds.Get(); ok {
			k := bucketKey{account, a, ids.decode(t, v.Currency)}
			if _, ok := c.proceeds[k]; ok {
				t.Fatalf("duplicate %+v", k)
			}
			c.proceeds[k] = amountChange(v.Amount)
			cost := ""
			if known, ok := v.CostBasis.Get(); ok {
				cost = known.Decimal().String()
			}
			c.costs[k] = cost
		}
	}
	for _, p := range pnls {
		if p.AccountID != ids.accounts[account] {
			t.Fatalf("P&L for %s want %s", p.AccountID, account)
		}
		put("/pnl", pnlChange(t, p.PnlOutcome))
	}
	return c
}

type proceedsOracle struct {
	t           *testing.T
	n           node.Node
	r           store.RealmStore
	db          *sql.DB
	ref         fw.Engine
	live        *proceedsEngine
	refIDs, ids proceedsIDs
	positions   []string
	currencies  []string
	fields      map[positionKey]map[string]string
	buckets     map[bucketKey]string
	costs       map[bucketKey]string
	mode        domain.SpotFundsLimitMode
	missingFX   bool
	eurUSD      string
	groups      int
	snapshot    []domain.Balance
	mutant      string
}

func newProceedsOracle(t *testing.T, reverse, missingFX bool, wrap func(store.Store) store.Store) *proceedsOracle {
	t.Helper()
	h := &proceedsOracle{t: t, fields: map[positionKey]map[string]string{}, buckets: map[bucketKey]string{}, costs: map[bucketKey]string{}, missingFX: missingFX, mode: domain.SpotFundsLimitModeTrackOnly}
	h.eurUSD = "1"
	h.positions = []string{"X", "Y"}
	h.currencies = []string{"USD", "EUR", "GBP"}
	assets := []string{"USD", "EUR", "X", "Y", "Z", "GBP"}
	accounts := []domain.AccountID{"A", "B"}
	if missingFX {
		accounts = accounts[:1]
	}
	snap := fw.Snapshot{SpotFundsLimitMode: h.mode}
	h.refIDs = proceedsIDs{map[domain.AccountID]param.AccountID{}, map[string]param.Asset{}, map[string]string{}}
	for i, code := range assets {
		id := 101 + i
		snap.Assets = append(snap.Assets, domain.Asset{Code: code, EngineAssetID: domain.EngineAssetID(id)})
		a, err := param.NewAsset(strconv.Itoa(id))
		must(t, "reference asset", err)
		h.refIDs.assets[code] = a
		h.refIDs.codes[a.String()] = code
	}
	for i, code := range accounts {
		id := uint64(201 + i)
		snap.Accounts = append(snap.Accounts, domain.Account{Code: code, EngineAccountID: domain.EngineAccountID(id), Currency: "USD"})
		h.refIDs.accounts[code] = param.NewAccountIDFromUint64(id)
	}
	ref, err := engine.NewOpenPitEngineBuildFunc()(snap)
	must(t, "build reference", err)
	t.Cleanup(func() { ref.Stop(); ref.CloseMarketDataService() })
	h.ref = ref
	builder := engine.NewOpenPitEngineBuildFunc()
	build := func(s fw.Snapshot) (fw.Engine, error) {
		h.snapshot = slices.Clone(s.Balances)
		if h.mutant == "seed" {
			s.Balances = slices.Clone(s.Balances)
			for i, b := range s.Balances {
				if b.Asset == "X" && len(b.ShortProceeds) == 2 {
					s.Balances[i].ShortProceeds = b.ShortProceeds[:1]
				}
			}
		}
		e, err := builder(s)
		if err != nil {
			return nil, err
		}
		h.live = observeProceeds(e)
		return h.live, nil
	}
	path := filepath.Join(t.TempDir(), "proceeds.db")
	if wrap == nil {
		h.n, h.r = newLocalNodeAt(t, path, build)
	} else {
		h.n, h.r = startLocalNode(t, wrap(openLocalNodeStore(t, path)), build, unexpectedFatalShutdown(t))
	}
	h.db, err = sql.Open("sqlite", path)
	must(t, "open database", err)
	t.Cleanup(func() {
		if err := h.db.Close(); err != nil {
			t.Error(err)
		}
	})
	if reverse {
		slices.Reverse(assets)
		slices.Reverse(accounts)
	}
	ctx, caller := systemCtx(), auth.SystemCaller()
	for _, code := range assets {
		_, err := h.n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: code}, caller)
		must(t, "create asset", err)
	}
	for _, code := range accounts {
		_, err := h.n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: code, Currency: "USD"}, caller, domain.MissingAssetReject)
		must(t, "create account", err)
	}
	_, setSpotFundsLimitModeErr := h.n.SetSpotFundsLimitMode(ctx, node.NewMutationKey(), h.mode, caller)
	must(t, "set mode", setSpotFundsLimitModeErr)
	h.resolve()
	return h
}

func (h *proceedsOracle) resolve() {
	h.ids = resolveProceedsIDs(h.t, h.live, slices.Collect(maps.Keys(h.refIDs.assets)), slices.Collect(maps.Keys(h.refIDs.accounts)))
}

func resolveProceedsIDs(t *testing.T, e fw.Engine, assets []string, accounts []domain.AccountID) proceedsIDs {
	t.Helper()
	ids := proceedsIDs{map[domain.AccountID]param.AccountID{}, map[string]param.Asset{}, map[string]string{}}
	for _, a := range assets {
		v, err := e.ResolveAsset(a)
		must(t, "resolve asset", err)
		ids.assets[a] = v
		ids.codes[v.String()] = a
	}
	for _, a := range accounts {
		v, err := e.AccountID(a)
		must(t, "resolve account", err)
		ids.accounts[a] = v
	}
	return ids
}

func (h *proceedsOracle) quotes() {
	if h.missingFX {
		return
	}
	now := time.Now()
	for _, pair := range [][3]string{{"EUR", "USD", h.eurUSD}, {"GBP", "USD", "1"}, {"EUR", "GBP", h.eurUSD}} {
		for _, side := range []struct {
			ids  proceedsIDs
			sink marketdata.Sink
		}{{h.refIDs, h.ref.MarketDataSink()}, {h.ids, h.n.CurrentMarketDataSink()}} {
			id := func(code string) domain.EngineAssetID {
				v, err := strconv.ParseUint(side.ids.assets[code].String(), 10, 64)
				must(h.t, "parse asset ID", err)
				return domain.EngineAssetID(v)
			}
			must(h.t, "publish quote", side.sink.Push(marketdata.QuoteUpdate{Base: id(pair[0]), Quote: id(pair[1]), Mark: pair[2], Bid: pair[2], Ask: pair[2], AsOf: now}))
		}
	}
}

func (h *proceedsOracle) apply(account domain.AccountID, c changes, execution bool) {
	for key, m := range c.fields {
		a, field, _ := strings.Cut(key, "/")
		k := positionKey{account, a}
		if h.fields[k] == nil {
			h.fields[k] = map[string]string{"available": "0", "held": "0", "incoming": "0"}
		}
		if m.absolute == "missing_fx" && !h.missingFX {
			h.t.Fatalf("unexpected halt %s %s", account, key)
		}
		h.fields[k][field] = m.absolute
	}
	for k, m := range c.proceeds {
		if m.absolute == "0" {
			delete(h.buckets, k)
			delete(h.costs, k)
		} else {
			h.buckets[k] = m.absolute
			cost, ok := c.costs[k]
			if !ok {
				h.t.Fatalf("missing published cost for %+v", k)
			}
			h.costs[k] = cost
		}
	}
	for k, f := range h.fields {
		if k.asset == "" {
			continue
		}
		net := number(h.t, f["available"]).Add(number(h.t, f["held"]))
		if execution && net.IsZero() && f["incoming"] == "0" {
			delete(f, "average")
		}
		// A report publishes the average of every position it changed that has one.
		if _, ok := c.fields[k.asset+"/average"]; execution && !ok && k.account == account {
			moved := decimal.Zero
			for _, field := range []string{"/available", "/held"} {
				if m, ok := c.fields[k.asset+field]; ok {
					moved = moved.Add(number(h.t, m.delta))
				}
			}
			if !moved.IsZero() {
				delete(f, "average")
			}
		}
		if net.IsZero() && f["average"] != "" {
			h.t.Fatalf("unsafe read of flat average %+v %v", k, f)
		}
		// Money in the account currency has no cost basis. Another currency is a
		// position opened at its constant rate: EUR at eurUSD, GBP at one.
		rate := "1"
		if k.asset == "EUR" {
			rate = h.eurUSD
		}
		if avg := f["average"]; avg != "" && (k.asset == "USD" || slices.Contains(h.currencies, k.asset) && avg != rate) {
			h.t.Fatalf("cash basis %+v %v", k, f)
		}
		for b := range h.buckets {
			if b.account == k.account && b.asset == k.asset && !net.IsNegative() {
				h.t.Fatalf("proceeds without short %+v %v", b, f)
			}
		}
	}
}

func (h *proceedsOracle) physical() map[bucketKey]string {
	rows, err := h.db.QueryContext(systemCtx(), `SELECT a.code,x.code,c.code,p.amount FROM balance_short_proceeds p
 LEFT JOIN account a ON a.id=p.account_id LEFT JOIN asset x ON x.id=p.asset_id
 LEFT JOIN asset c ON c.id=p.currency_asset_id`)
	must(h.t, "query proceeds", err)
	defer func() {
		if err := rows.Close(); err != nil {
			h.t.Error(err)
		}
	}()
	got := map[bucketKey]string{}
	for rows.Next() {
		var k bucketKey
		var v string
		must(h.t, "scan proceeds", rows.Scan(&k.account, &k.asset, &k.currency, &v))
		if _, ok := got[k]; ok {
			h.t.Fatalf("duplicate physical row %+v", k)
		}
		got[k] = number(h.t, v).String()
	}
	must(h.t, "read proceeds", rows.Err())
	return got
}

type discrepancy struct{ want, got string }

// Missing is distinct from a reported numeric zero.
func differences[K comparable](want, got map[K]string) map[K]discrepancy {
	d := make(map[K]discrepancy)
	for k, v := range want {
		if other, ok := got[k]; !ok || other != v {
			d[k] = discrepancy{v, other}
		}
	}
	for k, v := range got {
		if _, ok := want[k]; !ok {
			d[k] = discrepancy{"", v}
		}
	}
	return d
}

func (h *proceedsOracle) stored() {
	t := h.t
	t.Helper()
	if d := differences(h.buckets, h.physical()); len(d) != 0 {
		t.Fatalf("SQL proceeds differences %+v", d)
	}
	h.balances()
}

func (h *proceedsOracle) balances() {
	t := h.t
	check := func(k positionKey, name, got, want string) {
		if got != "" {
			got = number(t, got).String()
		}
		if got != want {
			t.Fatalf("stored %+v %s=%q want %q", k, name, got, want)
		}
	}
	for a := range h.refIDs.accounts {
		account, ok, err := h.r.GetAccount(systemCtx(), a)
		if err != nil || !ok {
			t.Fatalf("account %s: %v %v", a, ok, err)
		}
		k := positionKey{a, ""}
		pnl := h.fields[k]["pnl"]
		if pnl == "missing_fx" {
			if account.Pnl != "" || account.PnlHaltReason != "missing_fx" {
				t.Fatalf("account halt %+v", account)
			}
		} else {
			check(k, "pnl", account.Pnl, pnl)
			if account.PnlHaltReason != "" {
				t.Fatalf("account halt %+v", account)
			}
		}
	}
	for k, f := range h.fields {
		if k.asset == "" {
			continue
		}
		b, ok, err := h.r.GetBalance(systemCtx(), k.account, k.asset)
		must(t, "read balance", err)
		flat := f["available"] == "0" && f["held"] == "0" && f["incoming"] == "0"
		absent := flat && (f["pnl"] == "" || f["pnl"] == "0") && f["average"] == ""
		if ok == absent {
			t.Fatalf("parent %+v present=%v want fields %v got %+v", k, ok, f, b)
		}
		if !ok {
			continue
		}
		check(k, "available", b.Available, f["available"])
		check(k, "held", b.Held, f["held"])
		check(k, "incoming", b.Incoming, f["incoming"])
		check(k, "average", b.AverageEntryPrice, f["average"])
		for _, proceeds := range b.ShortProceeds {
			key := bucketKey{k.account, k.asset, proceeds.Currency}
			check(k, "proceeds cost/"+proceeds.Currency, proceeds.CostBasis, h.costs[key])
		}
		if f["pnl"] == "missing_fx" {
			if b.RealizedPnl != "" || b.RealizedPnlHaltReason != "missing_fx" {
				t.Fatalf("position halt %+v", b)
			}
		} else {
			check(k, "pnl", b.RealizedPnl, f["pnl"])
			if b.RealizedPnlHaltReason != "" {
				t.Fatalf("unexpected position halt %+v", b)
			}
		}
	}
}

func balanceModel(t *testing.T, a param.Asset, values model.AccountAdjustmentAmountValues, p optional.Option[model.AccountAdjustmentShortProceeds]) model.AccountAdjustment {
	op, err := model.NewAccountAdjustmentFromValues(model.AccountAdjustmentValues{
		BalanceOperation: optional.Some(model.NewAccountAdjustmentBalanceOperationFromValues(model.AccountAdjustmentBalanceOperationValues{Asset: optional.Some(a), ShortProceeds: p})),
		Amount:           optional.Some(model.NewAccountAdjustmentAmountFromValues(values)),
	})
	must(t, "build adjustment", err)
	return op
}

func (h *proceedsOracle) read(e fw.Engine, ids proceedsIDs) map[string]string {
	t := h.t
	got := map[string]string{}
	zero := param.NewDeltaAdjustmentAmount(param.NewPositionSizeZero())
	assets := slices.Concat(h.positions, h.currencies)
	for a, id := range ids.accounts {
		for _, asset := range assets {
			f := h.fields[positionKey{a, asset}]
			if f["average"] != "" && number(t, f["available"]).Add(number(t, f["held"])).IsZero() {
				t.Fatalf("unsafe probe %s %s", a, asset)
			}
			var ops []model.AccountAdjustment
			values := model.AccountAdjustmentAmountValues{Balance: optional.Some(zero), Held: optional.Some(zero), Incoming: optional.Some(zero)}
			ops = append(ops, balanceModel(t, ids.assets[asset], values, optional.None[model.AccountAdjustmentShortProceeds]()))
			if slices.Contains(h.positions, asset) {
				for _, cur := range h.currencies {
					ops = append(ops, balanceModel(t, ids.assets[asset], model.AccountAdjustmentAmountValues{}, optional.Some(model.AccountAdjustmentShortProceeds{Currency: ids.assets[cur], Amount: zero})))
				}
			}
			prefix := string(a) + "/" + asset + "/"
			for i, op := range ops {
				b, err := e.AsyncEngine().ApplyAccountAdjustment(systemCtx(), id, []model.AccountAdjustment{op}).Await(systemCtx())
				if err != nil || b.BatchError.IsSet() || len(b.Outcomes) != 1 || len(b.AccountBlocks) != 0 {
					t.Fatalf("probe %s %d: %+v %v", prefix, i, b, err)
				}
				c := ids.decodeRows(t, a, b.Outcomes, nil)
				for key, m := range c.fields {
					if m.delta != "0" && !strings.HasSuffix(key, "/average") {
						t.Fatalf("nonzero read %s %+v", key, m)
					}
					got[string(a)+"/"+key] = m.absolute
				}
				for k, m := range c.proceeds {
					if m.delta != "0" {
						t.Fatalf("nonzero read %+v %+v", k, m)
					}
					got[string(a)+"/"+k.asset+"/"+k.currency] = m.absolute
					got[string(a)+"/"+k.asset+"/"+k.currency+"/cost"] = c.costs[k]
				}
			}
			for _, field := range []string{"available", "held", "incoming", "average"} {
				want := f[field]
				if f == nil && field != "average" {
					want = "0"
				}
				if got[prefix+field] != want && e == h.ref {
					t.Fatalf("reference read %s%s=%s want %s", prefix, field, got[prefix+field], want)
				}
			}
			if e == h.ref && slices.Contains(h.positions, asset) {
				for _, cur := range h.currencies {
					want, ok := h.buckets[bucketKey{a, asset, cur}]
					if !ok {
						want = "0"
					}
					if got[prefix+cur+"/cost"] != h.costs[bucketKey{a, asset, cur}] {
						t.Fatalf("reference cost %s%s=%s want %s", prefix, cur, got[prefix+cur+"/cost"], h.costs[bucketKey{a, asset, cur}])
					}
					if got[prefix+cur] != want {
						t.Fatalf("reference read %s%s=%s want %s", prefix, cur, got[prefix+cur], want)
					}
				}
			}
		}
	}
	return got
}

func (h *proceedsOracle) checkpoint(point string) {
	h.t.Helper()
	h.quotes()
	h.stored()
	want, got := h.read(h.ref, h.refIDs), h.read(h.live, h.ids)
	if d := differences(want, got); len(d) != 0 {
		h.t.Fatalf("%s engine differences %+v", point, d)
	}
}

func (h *proceedsOracle) order(a domain.AccountID, x, c string, side domain.OrderSide, qty, price string) domain.Order {
	id, err := domain.NewExternalID()
	must(h.t, "new order ID", err)
	return domain.Order{ExternalID: id, Account: a, BaseAsset: x, QuoteAsset: c, Side: side, AmountKind: domain.OrderAmountKindQuantity, AmountValue: qty, Price: price}
}

func (h *proceedsOracle) side(o domain.Order) param.Side {
	switch o.Side {
	case domain.OrderSideBuy:
		return param.SideBuy
	case domain.OrderSideSell:
		return param.SideSell
	default:
		h.t.Fatalf("invalid side %s", o.Side)
		return 0
	}
}

func (h *proceedsOracle) source(o domain.Order) model.Order {
	q, err := param.NewQuantityFromString(o.AmountValue)
	must(h.t, "order quantity", err)
	p, err := param.NewPriceFromString(o.Price)
	must(h.t, "order price", err)
	m := model.NewOrder()
	v := m.EnsureOperationView()
	v.SetAccountID(h.refIDs.accounts[o.Account])
	v.SetInstrument(param.NewInstrument(h.refIDs.assets[o.BaseAsset], h.refIDs.assets[o.QuoteAsset]))
	v.SetSide(h.side(o))
	v.SetTradeAmount(param.NewQuantityTradeAmount(q))
	v.SetPrice(p)
	return m
}

type proceedsHold struct {
	order domain.Order
	lock  pretrade.Lock
	left  string
}

func (h *proceedsOracle) reserve(o domain.Order) (proceedsHold, rawTrade) {
	t, ctx := h.t, systemCtx()
	h.quotes()
	r, rejects, err := h.ref.AsyncEngine().ExecutePreTrade(ctx, h.source(o)).Await(ctx)
	if err != nil || len(rejects) != 0 || r == nil {
		t.Fatalf("reference reservation %+v: %v %v", o, rejects, err)
	}
	raw := captureReservation(r)
	_, err = r.CommitAndClose(ctx).Await(ctx)
	must(t, "commit reservation", err)
	must(t, "capture reservation", raw.err)
	h.apply(o.Account, h.refIDs.decodeRows(t, o.Account, raw.pre, nil), false)
	return proceedsHold{o, raw.lock, o.AmountValue}, raw
}

func (h *proceedsOracle) execute(hold *proceedsHold, qty string, raw rawTrade) (domain.ExecutionReportInput, rawTrade) {
	t, ctx := h.t, systemCtx()
	h.quotes()
	o := hold.order
	id, err := domain.NewExternalID()
	must(t, "new report ID", err)
	in := domain.ExecutionReportInput{Order: o.ExternalID, ExternalID: id, Account: o.Account, Side: o.Side, BaseAsset: o.BaseAsset, QuoteAsset: o.QuoteAsset}
	m := model.NewExecutionReport()
	op := m.EnsureOperationView()
	op.SetAccountID(h.refIDs.accounts[o.Account])
	op.SetInstrument(param.NewInstrument(h.refIDs.assets[o.BaseAsset], h.refIDs.assets[o.QuoteAsset]))
	op.SetSide(h.side(o))
	fill := m.EnsureFillView()
	must(t, "set fill lock", fill.SetLock(hold.lock.Bytes()))
	before, err := param.NewQuantityFromString(hold.left)
	must(t, "remaining quantity", err)
	fill.SetReservedAmountBefore(param.NewQuantityTradeAmount(before))
	raw.before = hold.left
	h.live.expect(t, o.ExternalID, hold.left)
	if qty == "" {
		in.OrderStatus = domain.OrderStatusCancelled
		hold.left = "0"
	} else {
		q, err := param.NewQuantityFromString(qty)
		must(t, "fill quantity", err)
		p, err := param.NewPriceFromString(o.Price)
		must(t, "fill price", err)
		fill.SetLastTrade(model.NewExecutionReportTrade(p, q))
		in.FillPrice, in.FillQuantity = o.Price, qty
		hold.left = before.Decimal().Sub(q.Decimal()).String()
		in.OrderStatus = domain.OrderStatusPartiallyFilled
		if hold.left == "0" {
			in.OrderStatus = domain.OrderStatusFilled
		}
	}
	in.LeavesQuantity = hold.left
	fill.SetIsFinal(hold.left == "0")
	raw.report = m
	raw.post, err = h.ref.AsyncEngine().ApplyExecutionReport(ctx, m).Await(ctx)
	must(t, "reference execution", err)
	h.apply(o.Account, h.refIDs.decodeRows(t, o.Account, raw.post.AccountAdjustments, raw.post.AccountPnls), true)
	return in, raw
}

func compareLocks(t *testing.T, got, want pretrade.Lock) {
	t.Helper()
	g, err := got.Entries()
	must(t, "actual lock", err)
	w, err := want.Entries()
	must(t, "reference lock", err)
	if len(g) == 0 || len(g) != len(w) {
		t.Fatalf("lock %+v want %+v", g, w)
	}
	for i, v := range g {
		if v.PolicyGroupID != w[i].PolicyGroupID || !v.Price.Decimal().Equal(w[i].Price.Decimal()) {
			t.Fatalf("lock entry %+v want %+v", v, w[i])
		}
	}
}

func (h *proceedsOracle) compare(o domain.Order, w rawTrade) changes {
	t := h.t
	t.Helper()
	g := h.live.trade(o.ExternalID)
	must(t, "capture trade", g.err)
	if len(w.lock.Bytes()) > 0 {
		compareLocks(t, g.lock, w.lock)
	}
	if w.before != "" {
		if g.before != w.before {
			t.Fatalf("report remainder %q want %q", g.before, w.before)
		}
		gf, ok := g.report.Fill().Get()
		if !ok {
			t.Fatal("missing report fill")
		}
		wf := w.report.Fill().MustGet()
		compareLocks(t, pretrade.NewLockFromBytes(gf.Lock()), pretrade.NewLockFromBytes(wf.Lock()))
	}
	gp, wp := h.ids.decodeRows(t, o.Account, g.pre, nil), h.refIDs.decodeRows(t, o.Account, w.pre, nil)
	if !reflect.DeepEqual(gp, wp) {
		t.Fatalf("reservation %+v want %+v", gp, wp)
	}
	got := h.ids.decodeRows(t, o.Account, g.post.AccountAdjustments, g.post.AccountPnls)
	want := h.refIDs.decodeRows(t, o.Account, w.post.AccountAdjustments, w.post.AccountPnls)
	if !reflect.DeepEqual(got, want) || len(g.post.AccountBlocks) != 0 || len(w.post.AccountBlocks) != 0 {
		t.Fatalf("execution %s %+v blocks %v want %+v blocks %v", o.ExternalID, got, g.post.AccountBlocks, want, w.post.AccountBlocks)
	}
	return want
}

func (h *proceedsOracle) reservation(hold proceedsHold) {
	d, err := h.r.GetOrder(systemCtx(), hold.order.ExternalID)
	must(h.t, "read reservation", err)
	left := number(h.t, hold.left)
	if !number(h.t, d.Order.ReservedQuantity).Equal(left) || !left.IsZero() && len(d.Order.Lock) == 0 {
		h.t.Fatalf("stored reserve %s lock %d want %s", d.Order.ReservedQuantity, len(d.Order.Lock), hold.left)
	}
}

func (h *proceedsOracle) open(o domain.Order) proceedsHold {
	hold, w := h.reserve(o)
	result, err := h.n.SubmitOrder(systemCtx(), node.NewMutationKey(), o, domain.MissingAccountReject, auth.SystemCaller(), nil)
	if err != nil || result.Verdict != domain.VerdictAccept {
		h.t.Fatalf("open %+v %v", result, err)
	}
	h.compare(o, w)
	h.reservation(hold)
	h.stored()
	return hold
}

func (h *proceedsOracle) report(hold *proceedsHold, qty string) (domain.ExecutionReportInput, changes) {
	in, w := h.execute(hold, qty, rawTrade{})
	_, err := h.n.ApplyExecutionReport(systemCtx(), node.NewMutationKey(), in, auth.SystemCaller())
	must(h.t, "apply report", err)
	c := h.compare(hold.order, w)
	h.reservation(*hold)
	h.stored()
	return in, c
}

func (h *proceedsOracle) immediate(o domain.Order) changes {
	hold, w := h.reserve(o)
	_, w = h.execute(&hold, o.AmountValue, w)
	out, _, err := h.n.SubmitImmediate(systemCtx(), node.NewMutationKey(), o, domain.MissingAccountReject, auth.SystemCaller(), nil)
	if err != nil || out.Status != domain.OrderStatusFilled || out.Verdict != domain.VerdictAccept {
		h.t.Fatalf("immediate %+v: %+v %v", o, out, err)
	}
	c := h.compare(o, w)
	h.stored()
	return c
}

func (h *proceedsOracle) sell(a domain.AccountID, x, c, qty, p string) changes {
	if h.mode != domain.SpotFundsLimitModeTrackOnly {
		h.t.Fatal("short sale outside track_only")
	}
	return h.immediate(h.order(a, x, c, domain.OrderSideSell, qty, p))
}

func (h *proceedsOracle) buy(a domain.AccountID, x, c, qty, p string) changes {
	return h.immediate(h.order(a, x, c, domain.OrderSideBuy, qty, p))
}

func (h *proceedsOracle) adjust(asset, value string, accept bool) {
	t, ctx := h.t, systemCtx()
	size, err := param.NewPositionSizeFromString(value)
	must(t, "position size", err)
	op := balanceModel(t, h.refIDs.assets[asset], model.AccountAdjustmentAmountValues{Balance: optional.Some(param.NewAbsoluteAdjustmentAmount(size))}, optional.None[model.AccountAdjustmentShortProceeds]())
	w, err := h.ref.AsyncEngine().ApplyAccountAdjustment(ctx, h.refIDs.accounts["A"], []model.AccountAdjustment{op}).Await(ctx)
	must(t, "reference adjustment", err)
	req := domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: asset, Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: value}}
	count := h.live.batches
	rec, err := h.n.ApplyAdjustment(ctx, node.NewMutationKey(), "A", "", req, domain.MissingAccountReject, auth.SystemCaller(), domain.MissingAssetReject)
	must(t, "apply adjustment", err)
	g := h.live.batch
	if h.live.batches != count+1 || g.BatchError.IsSet() == accept || w.BatchError.IsSet() == accept || (rec.Accepted != nil) != accept || (rec.Rejected != nil) == accept || len(g.AccountBlocks)+len(w.AccountBlocks) != 0 {
		t.Fatalf("adjust %s accepted=%v %+v raw %+v want %+v", value, accept, rec, g, w)
	}
	got, want := h.ids.decodeRows(t, "A", g.Outcomes, nil), h.refIDs.decodeRows(t, "A", w.Outcomes, nil)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("batch %+v want %+v", got, want)
	}
	if accept {
		m := want.fields[asset+"/available"]
		if m.delta == "0" || m.absolute != value {
			t.Fatalf("adjustment %+v", m)
		}
		if _, ok := want.fields[asset+"/average"]; !ok {
			delete(h.fields[positionKey{"A", asset}], "average")
		}
		h.apply("A", want, false)
	} else {
		gr, wr := g.BatchError.MustGet(), w.BatchError.MustGet()
		if len(wr.Rejects) != 1 || wr.Rejects[0].Code != reject.CodeInvalidFieldValue || gr.FailedAdjustmentIndex != wr.FailedAdjustmentIndex || !reflect.DeepEqual(h.ids.rejects(t, gr.Rejects), h.refIDs.rejects(t, wr.Rejects)) {
			t.Fatalf("adjustment rejection %+v want %+v", gr, wr)
		}
		records, err := h.r.ListAdjustments(ctx, "A", "", 1)
		must(t, "read adjustments", err)
		if len(records) != 1 || records[0].ExternalID != rec.ExternalID || records[0].Rejected == nil {
			t.Fatalf("missing rejection %+v", records)
		}
	}
	h.stored()
}

func (h *proceedsOracle) probe(asset, cur, price, code string) {
	h.check(h.order("A", asset, cur, domain.OrderSideBuy, "1", price), code)
}

// check dry-runs o on both engines and requires one reject of the code, or
// none.
func (h *proceedsOracle) check(o domain.Order, code string) {
	t, ctx := h.t, systemCtx()
	t.Helper()
	var w rawCheck
	chain := asyncengine.Chain(h.source(o), func(context.Context) (*rawCheck, error) { return &w, nil }).CheckOrder(func(_ context.Context, s *rawCheck, r asyncengine.OrderCheckResult) error {
		*s = captureCheck(r)
		return nil
	})
	_, err := chain.Run(ctx, h.ref.AsyncEngine()).Await(ctx)
	must(t, "reference probe", err)
	before := h.live.checks
	out, err := h.n.CheckOrder(ctx, domain.OrderProbe{Account: o.Account, BaseAsset: o.BaseAsset, QuoteAsset: o.QuoteAsset, Price: o.Price, AmountKind: o.AmountKind, AmountValue: o.AmountValue, Side: o.Side})
	must(t, "node probe", err)
	g := h.live.check
	verdict := domain.VerdictAccept
	if code != "" {
		verdict = domain.VerdictReject
	}
	if h.live.checks != before+1 || out.Verdict != verdict || len(out.Reviews) != 0 ||
		out.Passed != (code == "") || out.WouldBlock != nil || code != "" && (len(out.Rejects) != 1 || out.Rejects[0].Code != code) {
		t.Fatalf("published dry run %+v want %s %q", out, verdict, code)
	}
	for _, r := range []rawCheck{w, g} {
		must(t, "capture probe", r.err)
		if len(r.reviews) != 0 || r.block != nil || r.pass != (code == "") || code == "" && len(r.rejects) != 0 || code != "" && len(r.rejects) != 1 {
			t.Fatalf("raw check %+v want %q", r, code)
		}
		switch code {
		case "":
		case domain.RejectCodeInsufficientFunds:
			if v := r.rejects[0]; v.Code != reject.CodeInsufficientFunds || v.Reason != "spot funds insufficient" {
				t.Fatalf("funds reject %+v", v)
			}
		case domain.RejectCodePositionLimitExceeded:
			if v := r.rejects[0]; v.Code != reject.CodePositionLimitExceeded || v.Reason != "position limit exceeded" {
				t.Fatalf("position limit reject %+v", v)
			}
		case domain.RejectCodeShortSaleRestriction:
			if v := r.rejects[0]; v.Code != reject.CodeShortSaleRestriction {
				t.Fatalf("short sale reject %+v", v)
			}
		case "pnl_kill_switch_triggered":
			if v := r.rejects[0]; v.Scope != reject.ScopeAccount || v.Policy != "SpotFundsPolicy" || v.Code != reject.CodePnlKillSwitchTriggered || v.Reason != "account pnl calculation halted" || v.Details != "halt reason MissingFx" {
				t.Fatalf("halt reject %+v", v)
			}
		default:
			t.Fatalf("unexpected probe %s", code)
		}
	}
	if !reflect.DeepEqual(h.ids.rejects(t, g.rejects), h.refIDs.rejects(t, w.rejects)) {
		t.Fatalf("check %+v want %+v", g, w)
	}
	h.stored()
}

func (h *proceedsOracle) cash(cur string) decimal.Decimal {
	f := h.fields[positionKey{"A", cur}]
	if f == nil {
		return decimal.Zero
	}
	return number(h.t, f["available"])
}

func (h *proceedsOracle) modeProbe() {
	code := ""
	if h.mode == domain.SpotFundsLimitModeEnforce {
		code = domain.RejectCodeInsufficientFunds
	}
	if h.cash("USD").GreaterThanOrEqual(decimal.NewFromInt(10000)) {
		h.t.Fatal("probe within free cash")
	}
	h.probe("Z", "USD", "10000", code)
}

func (h *proceedsOracle) switchMode(mode domain.SpotFundsLimitMode) {
	must(h.t, "reference mode", h.ref.SetSpotFundsLimitMode(systemCtx(), mode))
	_, setSpotFundsLimitModeErr := h.n.SetSpotFundsLimitMode(systemCtx(), node.NewMutationKey(), mode, auth.SystemCaller())
	must(h.t, "node mode", setSpotFundsLimitModeErr)
	h.mode = mode
	h.modeProbe()
}

func (h *proceedsOracle) emptyGroup() string {
	h.groups++
	group := fmt.Sprintf("empty%d", h.groups)
	_, err := h.n.CreateGroup(systemCtx(), node.NewMutationKey(), domain.AccountGroup{Code: group}, auth.SystemCaller(), domain.MissingAssetReject)
	must(h.t, "create group", err)
	return group
}

func (h *proceedsOracle) publish(old *proceedsEngine, dispatcher *asyncengine.AsyncEngine) {
	if h.live == old || h.live.AsyncEngine() == dispatcher || old.Running() || !h.live.Running() || h.n.CurrentMarketDataSink() != h.live.MarketDataSink() {
		h.t.Fatal("replacement engine not published or old engine still running")
	}
	h.resolve()
	h.quotes()
	h.modeProbe()
}

func (h *proceedsOracle) rebuild() {
	group := h.emptyGroup()
	h.checkpoint("before rebuild")
	old, dispatcher := h.live, h.live.AsyncEngine()
	must(h.t, "delete group", h.n.DeleteGroup(systemCtx(), node.NewMutationKey(), group, true, auth.SystemCaller()))
	h.publish(old, dispatcher)
	h.checkpoint("after rebuild")
}
