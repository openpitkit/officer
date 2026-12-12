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
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"go.openpit.dev/officer/backuprestore"
	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/store/sqlite"
)

// restoreArchiveHTTP posts an overwrite restore of everything: the archive
// inline, as a JSON or ZIP file, or both.
func restoreArchiveHTTP(t *testing.T, router http.Handler, inline, file json.RawMessage, zipped bool) restAnswer {
	t.Helper()
	request := map[string]any{"scope": backup.Scope{All: true}, "mode": backup.RestoreModeOverwrite}
	if inline != nil {
		request["archive"] = inline
	}
	if file != nil {
		name := "backup.json"
		if zipped {
			var buf bytes.Buffer
			w := zip.NewWriter(&buf)
			entry, err := w.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := entry.Write(file); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			file, name = buf.Bytes(), "backup.zip"
		}
		request["archiveFile"], request["archiveFilename"] = []byte(file), name
	}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	return restCall(t, router, auth.SystemCaller(), http.MethodPost, "http://localhost:8787/api/v1/backup/restore", string(body))
}

func TestRestoreProceedsHTTP(t *testing.T) {
	app, _, _ := standaloneSession(t, "multi")
	router, err := app.BuildServeHandler(nil, "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	raw := func(version int, available, items string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{
			"credentialForm":"plaintext","unknown":true,
			"manifest":{"source":"test","createdAt":"2026-01-01T00:00:00Z","formatVersion":%d,"realm":{"code":"default"},"sections":["accounts_groups","positions"]},
			"data":{"accounts":[{"code":"desk"}],"assets":[{"code":"USD"},{"code":"AAPL"}],
			"balances":[{"account":"desk","asset":"AAPL","updatedAt":"2026-01-01T00:00:00Z",
				"available":"%s","shortProceeds":%s}]}}`, version, available, items))
	}
	const bucket = `[{"currency":"USD","amount":"5"}]`
	good := raw(7, "-2", bucket)
	check := func(inline, file json.RawMessage, zipped bool, want ...string) {
		t.Helper()
		got := restoreArchiveHTTP(t, router, inline, file, zipped)
		if len(want) == 0 {
			if got.status != http.StatusOK || !strings.Contains(got.body, "positions") {
				t.Fatalf("restore HTTP %d: %s", got.status, got.body)
			}
			return
		}
		requireValidationREST(t, "restore", got)
		for _, part := range append(want, "desk", "AAPL") {
			if !strings.Contains(got.body, part) {
				t.Errorf("restore missing %q in %s", part, got.body)
			}
		}
	}
	for _, items := range []string{"[]", bucket} {
		bad := raw(6, "-2", items)
		check(bad, nil, false, "version 6", "shortProceeds")
		check(nil, bad, false, "version 6", "shortProceeds")
		check(nil, bad, true, "version 6", "shortProceeds")
		check(good, bad, false, "version 6")
		check(bad, good, false)
	}
	for _, version := range []int{6, 7} {
		check(raw(version, "-2", "null"), nil, false)
	}
	check(raw(7, "-2", `[{"currency":"USD","amount":"0"}]`), nil, false, "USD", "positive")
	check(raw(7, "0", bucket), nil, false, "USD", "adjustment 0", "without a short")
	check(good, nil, false)
}

func TestRestoreProceedsOffline(t *testing.T) {
	t.Parallel()
	ctx := systemCtx()
	st, err := sqlite.New(filepath.Join(t.TempDir(), "offline.db"), domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	opts, lookup, err := backuprestore.FirstPartyOptions(backup.RestoreOptions{
		Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.BindExecutionPolicyProviders(lookup); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := st.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	before := refusedProceeds(t, r, "-1")
	archive, err := r.ExportBackup(ctx, opts.Scope)
	if err != nil {
		t.Fatal(err)
	}
	for _, items := range [][]domain.ShortProceeds{{}, before.ShortProceeds} {
		archive.Manifest.FormatVersion = 6
		archive.Data.Balances[0].ShortProceeds = items
		if _, err := r.RestoreBackup(ctx, archive, opts); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "version 6") {
			t.Errorf("format 6 restore %+v: %v", items, err)
		}
	}
	archive.Manifest.FormatVersion = backup.FormatVersion
	must(t, "untouched offline balance", r.UpsertBalance(ctx, domain.Balance{Account: "other", Asset: "AAPL", Available: "-1", Held: "0", Incoming: "0",
		ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "1"}}}))
	check := opts.CheckBalanceSeed
	calls := 0
	opts.CheckBalanceSeed = func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
		calls++
		if len(rows) != 1 || rows[0].Account != "desk" || rows[0].Asset != "AAPL" {
			t.Fatalf("offline seed set: %+v", rows)
		}
		return check(rows, accounts, assets)
	}
	archive.Data.Balances[0].Available = "0"
	if _, err := r.RestoreBackup(ctx, archive, opts); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "without a short") {
		t.Fatalf("offline SDK refusal: %v", err)
	}
	archive.Data.Balances[0].Available = "-2"
	archive.Data.Balances[0].ShortProceeds = []domain.ShortProceeds{{Currency: "USD", Amount: "2"}}
	if _, err := r.RestoreBackup(ctx, archive, opts); err != nil || calls != 2 {
		t.Fatalf("offline seed calls=%d err=%v", calls, err)
	}
	want := []domain.ShortProceeds{{Currency: "USD", Amount: "2"}}
	if got, ok, err := r.GetBalance(ctx, "desk", "AAPL"); err != nil || !ok || got.Available != "-2" || !reflect.DeepEqual(got.ShortProceeds, want) {
		t.Fatalf("offline balance %+v: %v", got, err)
	}
}

func TestRestoreProceedsCompensation(t *testing.T) {
	t.Parallel()
	for _, installed := range []bool{false, true} {
		t.Run(fmt.Sprint(installed), func(t *testing.T) {
			ctx := systemCtx()
			st := openLocalNodeStore(t, filepath.Join(t.TempDir(), "rollback.db"))
			t.Cleanup(func() { _ = st.Close() })
			r, err := st.ForRealm(ctx, domain.DefaultRealm)
			if err != nil {
				t.Fatal(err)
			}
			before := refusedProceeds(t, r, "-2")
			must(t, "untouched cash", r.UpsertBalance(ctx, domain.Balance{Account: "other", Asset: "USD", Available: "7"}))
			account, ok, err := r.GetAccount(ctx, "desk")
			if err != nil || !ok {
				t.Fatalf("initial account: %v", err)
			}
			cause := errors.New("restore audit failed")
			audited, checked := false, false
			wrapped := restoreAuditStore{st, func(current store.RealmStore) error {
				got, ok, err := current.GetAccount(ctx, "desk")
				if err != nil || !ok || !got.Archived {
					t.Fatalf("forward archive %+v: %v", got, err)
				}
				audited = true
				return cause
			}}
			var options []node.LocalOption
			if installed {
				options = append(options, node.WithBalanceSeedCheck(func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
					if !audited && len(rows) == 1 && rows[0].Account == "other" && rows[0].Asset == "USD" {
						return engine.CheckBalanceSeed(rows, accounts, assets)
					}
					if !audited || !reflect.DeepEqual(rows, []domain.Balance{before}) {
						t.Fatalf("compensating seed %+v audited=%t", rows, audited)
					}
					checked = true
					return engine.CheckBalanceSeed(rows, accounts, assets)
				}))
			}
			n, _, err := node.NewLocalNode(ctx, domain.DefaultRealm, wrapped, engine.NewOpenPitEngineBuildFunc(), unexpectedFatalShutdown(t), options...)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = n.Close() })
			opts := backup.RestoreOptions{Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite, CheckBalanceSeed: engine.CheckBalanceSeed}
			archive, err := r.ExportBackup(ctx, opts.Scope)
			if err != nil {
				t.Fatal(err)
			}
			if !installed {
				archive.Data.Balances[0].Available = "-4"
				for _, check := range []backup.BalanceSeedCheck{nil, engine.CheckBalanceSeed} {
					opts.CheckBalanceSeed = check
					_, _, err = n.RestoreBackup(ctx, node.NewMutationKey(), archive, opts, auth.SystemCaller())
					if err == nil || errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "requires a balance seed check") {
						t.Fatalf("missing node check for balance: %v", err)
					}
				}
			}
			// Only the store adds accounts_groups back to the audit-only scope.
			// Matching normalization would remove this compensating reactivation.
			opts.Scope = backup.Scope{Sections: []backup.Section{backup.SectionAuditLog}}
			archive.Manifest.Sections = opts.Scope.Sections
			archive.Data.Accounts[0].Archived = true
			_, _, err = n.RestoreBackup(ctx, node.NewMutationKey(), archive, opts, auth.SystemCaller())
			if installed {
				if !errors.Is(err, cause) || !audited || !checked {
					t.Fatalf("rollback audited=%t checked=%t err=%v", audited, checked, err)
				}
			} else if err == nil || errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "requires a balance seed check") || audited {
				t.Fatalf("missing node check for status: audited=%t err=%v", audited, err)
			}
			after, ok, err := r.GetAccount(ctx, "desk")
			if err != nil || !ok || after.Archived || after.EngineAccountID != account.EngineAccountID {
				t.Fatalf("after rollback %+v: %v", after, err)
			}
			if b, ok, err := r.GetBalance(ctx, "desk", "AAPL"); err != nil || !ok || !reflect.DeepEqual(before, b) {
				t.Fatalf("after rollback %+v: %v", b, err)
			}
		})
	}
}

// usdDesk is a node whose account "desk" counts P&L in USD and holds ten AAPL
// bought at 50.
type usdDesk struct {
	*shortLimitNode
	orders int
}

func newUSDDesk(t *testing.T) *usdDesk {
	t.Helper()
	h := &usdDesk{shortLimitNode: newShortLimitNode(t)}
	ctx, caller := systemCtx(), auth.SystemCaller()
	_, err := h.n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: "EUR"}, caller)
	must(t, "asset", err)
	_, setAccountCurrencyErr := h.n.SetAccountCurrency(ctx, node.NewMutationKey(), "desk", "USD", caller, domain.MissingAssetReject)
	must(t, "currency", setAccountCurrencyErr)
	h.set("10", domain.AdjustmentRequest{Asset: "AAPL", AverageEntryPrice: "50"})
	return h
}

// set applies an operator's adjustment that leaves quantity of its asset.
func (h *usdDesk) set(quantity string, req domain.AdjustmentRequest) {
	h.t.Helper()
	req.Balance = &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: quantity}
	h.adjust(req)
}

func (h *usdDesk) adjust(req domain.AdjustmentRequest) {
	h.t.Helper()
	req.Type = domain.AdjustmentTypeCorrection
	rec, err := h.n.ApplyAdjustment(systemCtx(), node.NewMutationKey(), "desk", "", req,
		domain.MissingAccountReject, auth.SystemCaller(), domain.MissingAssetReject)
	if err != nil || rec.Rejected != nil {
		h.t.Fatalf("adjust %+v: %+v %v", req, rec.Rejected, err)
	}
}

func (h *usdDesk) order(side domain.OrderSide, base, quote, quantity, price string) domain.Order {
	h.orders++
	return domain.Order{
		ExternalID: domain.ExternalID(fmt.Sprintf("order-%d", h.orders)), Account: "desk", BaseAsset: base, QuoteAsset: quote,
		Side: side, AmountKind: domain.OrderAmountKindQuantity, AmountValue: quantity, Price: price,
	}
}

func (h *usdDesk) trade(o domain.Order) {
	h.t.Helper()
	out, _, err := h.n.SubmitImmediate(systemCtx(), node.NewMutationKey(), o, domain.MissingAccountReject, auth.SystemCaller(), nil)
	if err != nil || out.Status != domain.OrderStatusFilled {
		h.t.Fatalf("trade %+v: %+v %v", o, out, err)
	}
}

func (h *usdDesk) open(o domain.Order) {
	h.t.Helper()
	out, err := h.n.SubmitOrder(systemCtx(), node.NewMutationKey(), o, domain.MissingAccountReject, auth.SystemCaller(), nil)
	if err != nil || out.Verdict != domain.VerdictAccept {
		h.t.Fatalf("open %+v: %+v %v", o, out, err)
	}
}

func (h *usdDesk) balance(asset string) (domain.Balance, bool) {
	h.t.Helper()
	b, ok, err := h.r.GetBalance(systemCtx(), "desk", asset)
	must(h.t, "read balance", err)
	return b, ok
}

func (h *usdDesk) requireAccountHalt(want domain.PnlHaltReason) {
	h.t.Helper()
	account, ok, err := h.r.GetAccount(systemCtx(), "desk")
	must(h.t, "read account", err)
	if !ok || account.PnlHaltReason != want {
		h.t.Fatalf("account P&L=%q halt=%q found=%t, want halt %q", account.Pnl, account.PnlHaltReason, ok, want)
	}
}

// An archive made before a position had P&L takes it back out of the running
// engine, so the next sale counts from nothing.
func TestRestoreDropsRealizedPnl(t *testing.T) {
	t.Parallel()
	h := newUSDDesk(t)
	a, opts := h.export(backup.SectionPositions)
	sell := func(when string) {
		t.Helper()
		h.trade(h.order(domain.OrderSideSell, "AAPL", "USD", "5", "60"))
		if b, ok := h.balance("AAPL"); !ok || b.RealizedPnl != "50" {
			t.Fatalf("%s: P&L=%q found=%t, want 50", when, b.RealizedPnl, ok)
		}
	}
	sell("before the restore")
	must(t, "restore", h.restore(a, opts, auth.SystemCaller()))
	if b, ok := h.balance("AAPL"); !ok || b.RealizedPnl != "" || b.AverageEntryPrice != "50" {
		t.Fatalf("restored %+v found=%t", b, ok)
	}
	sell("after the restore")
}

// A position closed with its P&L halted leaves no row in storage, but the engine
// still remembers the halt. An archive that opens it again takes the halt away.
func TestRestoreDropsHaltOfClosedPosition(t *testing.T) {
	t.Parallel()
	h := newUSDDesk(t)
	a, opts := h.export(backup.SectionPositions)
	h.trade(h.order(domain.OrderSideSell, "AAPL", "EUR", "5", "60"))
	if b, ok := h.balance("AAPL"); !ok || b.RealizedPnlHaltReason != domain.PnlHaltReasonMissingFx {
		t.Fatalf("sold without a rate %+v found=%t", b, ok)
	}
	h.set("0", domain.AdjustmentRequest{Asset: "AAPL"})
	if b, ok := h.balance("AAPL"); ok {
		t.Fatalf("closed position still listed %+v", b)
	}
	must(t, "restore", h.restore(a, opts, auth.SystemCaller()))
	h.trade(h.order(domain.OrderSideSell, "AAPL", "USD", "5", "60"))
	if b, ok := h.balance("AAPL"); !ok || b.RealizedPnl != "50" || b.RealizedPnlHaltReason != "" {
		t.Fatalf("sale after the restore %+v found=%t, want P&L 50", b, ok)
	}
}

// An archive takes the price away from an open position. The sale that follows
// has no cost basis, so it books no P&L from the price the engine held before.
func TestRestoreDropsAveragePrice(t *testing.T) {
	t.Parallel()
	h := newUSDDesk(t)
	a, opts := h.export(backup.SectionPositions)
	for i, b := range a.Data.Balances {
		if b.Account == "desk" && b.Asset == "AAPL" {
			a.Data.Balances[i].Available, a.Data.Balances[i].AverageEntryPrice = "5", ""
		}
	}
	must(t, "restore", h.restore(a, opts, auth.SystemCaller()))
	h.trade(h.order(domain.OrderSideSell, "AAPL", "USD", "5", "60"))
	h.requireAccountHalt(domain.PnlHaltReasonMissingCostBasis)
}

// Cash deposited without a price has no cost basis to lose, so paying with it
// only moves the quantity. After a halt the engine takes the price for lost and
// stops the account; an archive made before the halt takes that away too.
func TestRestoreDropsLostCostBasis(t *testing.T) {
	t.Parallel()
	for _, restored := range []bool{false, true} {
		t.Run(fmt.Sprintf("restored=%v", restored), func(t *testing.T) {
			t.Parallel()
			h := newUSDDesk(t)
			h.set("10", domain.AdjustmentRequest{Asset: "EUR"})
			a, opts := h.export(backup.SectionPositions)
			h.set("10", domain.AdjustmentRequest{Asset: "EUR", RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx})
			want := domain.PnlHaltReasonMissingCostBasis
			if restored {
				must(t, "restore", h.restore(a, opts, auth.SystemCaller()))
				want = ""
			}
			ids := make(map[string]domain.EngineAssetID)
			assets, err := h.n.ListAssets(systemCtx())
			must(t, "assets", err)
			for _, asset := range assets {
				ids[asset.Code] = asset.EngineAssetID
			}
			must(t, "quote", h.n.CurrentMarketDataSink().Push(marketdata.QuoteUpdate{
				Base: ids["EUR"], Quote: ids["USD"], Mark: "1.1", Bid: "1.1", Ask: "1.1", AsOf: time.Now(),
			}))
			h.trade(h.order(domain.OrderSideBuy, "MSFT", "EUR", "1", "1"))
			h.requireAccountHalt(want)
		})
	}
}

// A sale by volume reserves a quantity with more digits than the engine keeps
// for the rest. Neither the reservation nor its cancel changes the position, so
// it keeps its price.
func TestReservationKeepsAveragePrice(t *testing.T) {
	t.Parallel()
	h := newUSDDesk(t)
	h.set("100", domain.AdjustmentRequest{Asset: "AAPL"})
	o := h.order(domain.OrderSideSell, "AAPL", "USD", "200", "60")
	o.AmountKind = domain.OrderAmountKindVolume
	h.open(o)
	b, ok := h.balance("AAPL")
	if sum := decimal.RequireFromString(b.Available).Add(decimal.RequireFromString(b.Held)); !ok || sum.Equal(decimal.NewFromInt(100)) {
		t.Fatalf("reserved %+v found=%t, want a rounded rest", b, ok)
	}
	if b.AverageEntryPrice != "50" {
		t.Fatalf("average after the reservation %q, want 50", b.AverageEntryPrice)
	}
	_, err := h.n.ApplyExecutionReport(systemCtx(), node.NewMutationKey(), domain.ExecutionReportInput{
		ExternalID: "cancel", Order: o.ExternalID, OrderStatus: domain.OrderStatusCancelled, LeavesQuantity: "0",
	}, auth.SystemCaller())
	must(t, "cancel", err)
	if b, ok := h.balance("AAPL"); !ok || !decimal.RequireFromString(b.Held).IsZero() || b.AverageEntryPrice != "50" {
		t.Fatalf("after the cancel %+v found=%t, want average 50", b, ok)
	}
}

// An adjustment that turns the position over through held alone takes the price
// of the old side away. The account currency is always worth one.
func TestHeldTurnsPositionOver(t *testing.T) {
	t.Parallel()
	h := newUSDDesk(t)
	h.set("100", domain.AdjustmentRequest{Asset: "USD", AverageEntryPrice: "0.99"})
	for _, tc := range []struct{ asset, held, average string }{
		{"AAPL", "-4", "50"}, {"AAPL", "-15", ""}, {"USD", "-150", "1"},
	} {
		h.adjust(domain.AdjustmentRequest{
			Asset: tc.asset, Held: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: tc.held},
		})
		if b, ok := h.balance(tc.asset); !ok || b.Held != tc.held || b.AverageEntryPrice != tc.average {
			t.Fatalf("%s after held %s: %+v found=%t, want average %q", tc.asset, tc.held, b, ok, tc.average)
		}
	}
	h.trade(h.order(domain.OrderSideBuy, "AAPL", "USD", "1", "60"))
	h.requireAccountHalt(domain.PnlHaltReasonMissingCostBasis)
}

// A report with an empty fill only brings a fee, so the position keeps its price.
func TestEmptyFillKeepsAveragePrice(t *testing.T) {
	t.Parallel()
	h := newUSDDesk(t)
	o := h.order(domain.OrderSideSell, "AAPL", "USD", "2", "60")
	h.open(o)
	for i, fill := range []struct {
		quantity string
		fee      *domain.Commission
	}{{"1", nil}, {"0_0", &domain.Commission{Currency: "USD", Amount: "1"}}} {
		_, err := h.n.ApplyExecutionReport(systemCtx(), node.NewMutationKey(), domain.ExecutionReportInput{
			ExternalID: domain.ExternalID(fmt.Sprintf("fill-%d", i)), Order: o.ExternalID,
			OrderStatus:  domain.OrderStatusPartiallyFilled,
			FillQuantity: fill.quantity, FillPrice: "60", LeavesQuantity: "1", Commission: fill.fee,
		}, auth.SystemCaller())
		must(t, "fill", err)
	}
	if b, ok := h.balance("AAPL"); !ok || b.Available != "8" || b.Held != "1" || b.AverageEntryPrice != "50" || b.RealizedPnl != "9" {
		t.Fatalf("after an empty fill %+v found=%t, want 8 and 1 held at 50, P&L 9", b, ok)
	}
}

// A purchase without a rate loses the price of the position even when its fee
// takes the bought quantity back.
func TestFeeCancellingFillDropsAveragePrice(t *testing.T) {
	t.Parallel()
	h := newUSDDesk(t)
	h.set("100", domain.AdjustmentRequest{Asset: "EUR"})
	o := h.order(domain.OrderSideBuy, "AAPL", "EUR", "1", "60")
	h.open(o)
	_, err := h.n.ApplyExecutionReport(systemCtx(), node.NewMutationKey(), domain.ExecutionReportInput{
		ExternalID: "fill", Order: o.ExternalID, OrderStatus: domain.OrderStatusFilled,
		FillQuantity: "1", FillPrice: "60", LeavesQuantity: "0",
		Commission: &domain.Commission{Currency: "AAPL", Amount: "1"},
	}, auth.SystemCaller())
	must(t, "fill", err)
	if b, ok := h.balance("AAPL"); !ok || b.Available != "10" || b.AverageEntryPrice != "" {
		t.Fatalf("after the fill %+v found=%t, want 10 without a price", b, ok)
	}
}
