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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/officer/backuprestore"
	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	fw "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pkg/optional"
)

func TestProceedsCostLifecycle(t *testing.T) {
	for _, route := range []string{"continuous", "restart", "partial restart", "offline archive", "online archive"} {
		t.Run(route, func(t *testing.T) {
			ctx, caller := systemCtx(), auth.SystemCaller()
			fixture := newProceedsCostFixture(t)
			n, r, path, ids := fixture.n, fixture.r, fixture.path, fixture.ids
			var a domain.Account
			var err error
			quote := func(base, price string) {
				t.Helper()
				must(t, "quote", n.CurrentMarketDataSink().Push(marketdata.QuoteUpdate{Base: ids[base], Quote: ids["USD"], Mark: price, Bid: price, Ask: price, AsOf: time.Now()}))
			}
			fill := func(side domain.OrderSide, qty string) {
				t.Helper()
				out, _, err := n.SubmitImmediate(ctx, node.NewMutationKey(), domain.Order{Account: "desk", ExternalID: domain.ExternalID(fmt.Sprintf("%s-%s", side, qty)), BaseAsset: "AAPL", QuoteAsset: "EUR", Side: side, AmountKind: domain.OrderAmountKindQuantity, AmountValue: qty, Price: "0.05"}, domain.MissingAccountReject, caller, nil)
				if err != nil || out.Status != domain.OrderStatusFilled {
					t.Fatalf("fill %+v: %v", out, err)
				}
			}
			quote("EUR", "50000")
			quote("AAPL", "2500")
			fill(domain.OrderSideSell, "1")
			quote("EUR", "60000")
			quote("AAPL", "3000")
			if route == "partial restart" {
				fill(domain.OrderSideBuy, "0.4")
			}
			switch route {
			case "restart", "partial restart":
				must(t, "close", n.Close())
				n, r = newLocalNodeAt(t, path, fixture.build)
			case "offline archive", "online archive":
				scope := backup.Scope{Sections: []backup.Section{backup.SectionAccountsGroups, backup.SectionPositions, backup.SectionGeneralSettings}}
				archive, err := r.ExportBackup(ctx, scope)
				must(t, "export", err)
				data, err := json.Marshal(archive)
				must(t, "encode archive", err)
				var decoded backup.Archive
				must(t, "decode archive", json.Unmarshal(data, &decoded))
				if route == "online archive" {
					_, err = n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "AAPL", ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "EUR", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0.01"}}}, domain.MissingAccountReject, caller, domain.MissingAssetReject)
					must(t, "change live proceeds before restore", err)
					_, _, err = n.RestoreBackup(ctx, node.NewMutationKey(), decoded, backup.RestoreOptions{Scope: scope, Mode: backup.RestoreModeOverwrite}, caller)
					must(t, "online restore", err)
				} else {
					must(t, "close", n.Close())
					st := openLocalNodeStore(t, filepath.Join(t.TempDir(), "restored.db"))
					restored, err := st.ForRealm(ctx, domain.DefaultRealm)
					must(t, "realm", err)
					opts, _, err := backuprestore.FirstPartyOptions(backup.RestoreOptions{Scope: scope, Mode: backup.RestoreModeOverwrite}, false)
					must(t, "options", err)
					_, err = restored.RestoreBackup(ctx, decoded, opts)
					must(t, "offline restore", err)
					n, r = startLocalNode(t, st, fixture.build, unexpectedFatalShutdown(t))
				}
			}
			assets, err := r.ListAssets(ctx)
			must(t, "restored asset identities", err)
			for _, asset := range assets {
				ids[asset.Code] = asset.EngineAssetID
			}
			quote("EUR", "60000")
			quote("AAPL", "3000")
			qty := "1"
			if route == "partial restart" {
				qty = "0.6"
			}
			fill(domain.OrderSideBuy, qty)
			// -1 * (3000 - 2500) + (0.05 * 60000 - 2500) = 0, also in two covers.
			b, exists, err := r.GetBalance(ctx, "desk", "AAPL")
			must(t, "position", err)
			if exists && (b.RealizedPnlHaltReason != "" || b.RealizedPnl == "" || !number(t, b.RealizedPnl).IsZero()) {
				t.Fatalf("covered position %+v", b)
			}
			a, exists, err = r.GetAccount(ctx, "desk")
			must(t, "account", err)
			if !exists || a.PnlHaltReason != "" || a.Pnl == "" || !number(t, a.Pnl).IsZero() {
				t.Fatalf("covered account %+v", a)
			}
		})
	}
}

func TestProceedsCostRESTValidation(t *testing.T) {
	n, r := newLocalNode(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	router := restRouter(t, newOfficerService(t, n, nil, nil), nil)
	_, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: "EUR"}, caller)
	must(t, "asset", err)
	for _, tc := range []struct{ amount, cost string }{{"0", "1"}, {"0.00", "0"}, {"-0", "-1"}, {"1", "bad"}} {
		body := `{"type":"correction","asset":"NEW","shortProceeds":{"currency":"EUR","amount":{"mode":"absolute","value":"` + tc.amount + `"},"costBasis":"` + tc.cost + `"}}`
		got := restCall(t, router, caller, http.MethodPost, "/accounts/absent/adjustments?missingAccount=create&missingAsset=create", body)
		if got.status != 422 || !strings.Contains(got.body, `"validation"`) || !strings.Contains(got.body, "/shortProceeds/costBasis") || strings.Contains(got.body, "unknown_field") {
			t.Errorf("%s: %d %s", body, got.status, got.body)
		}
	}
	accounts, err := r.ListAccounts(ctx)
	must(t, "accounts", err)
	if len(accounts) != 0 {
		t.Fatalf("provisioned accounts %+v", accounts)
	}
	assets, err := r.ListAssets(ctx)
	must(t, "assets", err)
	for _, a := range assets {
		if a.Code == "NEW" {
			t.Fatal("provisioned NEW")
		}
	}
}

func TestProceedsCostMissingQuotes(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		asset, proceeds, reverse bool
		missing                  string
	}{
		{name: "both", missing: `["AAPL","EUR"]`},
		{name: "only proceeds", asset: true, missing: `["EUR"]`},
		{name: "only asset", proceeds: true, missing: `["AAPL"]`},
		{name: "reverse enough", asset: true, proceeds: true, reverse: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, caller := systemCtx(), auth.SystemCaller()
			n, r := newLocalNode(t)
			ids := map[string]domain.EngineAssetID{}
			for _, code := range []string{"USD", "EUR", "AAPL"} {
				a, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: code}, caller)
				must(t, "asset", err)
				ids[code] = a.EngineAssetID
			}
			_, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk", Currency: "USD"}, caller, domain.MissingAssetReject)
			must(t, "account", err)
			row := domain.Balance{Account: "desk", Asset: "AAPL", Available: "-1", Held: "0", Incoming: "0", AverageEntryPrice: "100"}
			must(t, "cost", json.Unmarshal([]byte(`[{"currency":"EUR","amount":"2","costBasis":"2"}]`), &row.ShortProceeds))
			must(t, "store", r.UpsertBalance(ctx, row))
			for _, code := range []string{"AAPL", "EUR"} {
				if code == "AAPL" && !tc.asset || code == "EUR" && !tc.proceeds {
					continue
				}
				base, quote := ids[code], ids["USD"]
				if tc.reverse {
					base, quote = quote, base
				}
				must(t, "quote", n.CurrentMarketDataSink().Push(marketdata.QuoteUpdate{Base: base, Quote: quote, Mark: "1", AsOf: time.Now()}))
			}
			router := restRouter(t, newOfficerService(t, n, nil, nil), nil)
			got := restCall(t, router, caller, http.MethodGet, "/balances?account=desk&asset=AAPL", "")
			var page struct {
				Balances []map[string]json.RawMessage `json:"balances"`
			}
			if got.status != 200 || json.Unmarshal([]byte(got.body), &page) != nil || len(page.Balances) != 1 {
				t.Fatalf("list %d %s", got.status, got.body)
			}
			missing := string(page.Balances[0]["unrealizedPnlMissingQuotes"])
			if missing != tc.missing {
				t.Fatalf("missing assets = %s want %s", missing, tc.missing)
			}
		})
	}
}

func TestBalanceAccountArchivedWire(t *testing.T) {
	n, r := newLocalNode(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	for _, code := range []string{"USD", "AAPL"} {
		_, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: code}, caller)
		must(t, "asset", err)
	}
	for _, account := range []domain.AccountID{"active", "archived"} {
		_, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: account, Currency: "USD"}, caller, domain.MissingAssetReject)
		must(t, "account", err)
		must(t, "halted position", r.UpsertBalance(ctx, domain.Balance{
			Account: account, Asset: "AAPL", Available: "1", Held: "0", Incoming: "0",
			AverageEntryPrice: "100", RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx,
		}))
	}
	_, _, err := n.SetAccountArchived(ctx, node.NewMutationKey(), "archived", node.AccountStatusChange{Archived: true}, caller)
	must(t, "archive account", err)
	_, err = n.SetBalanceRealizedPnl(ctx, node.NewMutationKey(), "archived", "AAPL", "0",
		domain.MissingAccountReject, caller, domain.MissingAssetReject)
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("archived position adjustment = %v, want conflict", err)
	}
	router := restRouter(t, newOfficerService(t, n, nil, nil), nil)
	got := restCall(t, router, caller, http.MethodGet, "/balances?asset=AAPL", "")
	var page struct {
		Balances []map[string]any `json:"balances"`
		Total    int              `json:"total"`
	}
	if got.status != http.StatusOK || json.Unmarshal([]byte(got.body), &page) != nil ||
		page.Total != 2 || len(page.Balances) != 2 {
		t.Fatalf("balance list = %d %s", got.status, got.body)
	}
	want := map[string]bool{"active": false, "archived": true}
	for _, row := range page.Balances {
		account, _ := row["account"].(string)
		expected, found := want[account]
		archived, present := row["accountArchived"].(bool)
		if !found || !present || archived != expected {
			t.Fatalf("accountArchived on %s = %+v, want %v", account, row, expected)
		}
		if row["realizedPnlHaltReason"] != "missing_fx" || row["unrealizedPnlHaltReason"] != "missing_fx" {
			t.Fatalf("halted position = %+v", row)
		}
		delete(want, account)
	}
	if len(want) != 0 {
		t.Fatalf("missing balance rows: %+v", want)
	}
}

func TestProceedsCostMCPAgentGuard(t *testing.T) {
	n, r := newLocalNode(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	for _, code := range []string{"USD", "EUR"} {
		_, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: code}, caller)
		must(t, "asset", err)
	}
	_, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk", Currency: "USD"}, caller, domain.MissingAssetReject)
	must(t, "account", err)
	src := enabledControlPlaneSource{frameworkmcp.SourceFor(newOfficerService(t, n, nil, nil))}
	res := callTool[map[string]any](t, src, "apply_adjustment", map[string]any{
		"account": "desk", "missingAccount": "reject", "missingAsset": "reject",
		"adjustment": map[string]any{"asset": "USD", "type": "correction", "shortProceeds": map[string]any{"currency": "EUR", "amount": map[string]any{"mode": "delta", "value": "0"}, "costBasis": "0"}},
	})
	requireToolError(t, res.IsError)
	if text := textContent(res.Content); !strings.HasPrefix(text, "loosening_refused: ") {
		t.Fatalf("agent cost: %s", text)
	}
	rows, err := r.ListAdjustments(ctx, "desk", "", 10)
	must(t, "history", err)
	if len(rows) != 0 {
		t.Fatal("agent wrote an adjustment")
	}
}

func TestProceedsCostUnknownRecovery(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprint(restart), func(t *testing.T) {
			ctx, caller := systemCtx(), auth.SystemCaller()
			fixture := newProceedsCostFixture(t)
			n, r, path, ids := fixture.n, fixture.r, fixture.path, fixture.ids
			var err error
			req := domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "AAPL", Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "-1"}, AverageEntryPrice: "2500", ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "EUR", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "0.05"}}}
			_, err = n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", req, domain.MissingAccountReject, caller, domain.MissingAssetReject)
			must(t, "unknown proceeds", err)
			quote := func() {
				for code, price := range map[string]string{"AAPL": "3000", "EUR": "60000"} {
					must(t, "quote", n.CurrentMarketDataSink().Push(marketdata.QuoteUpdate{Base: ids[code], Quote: ids["USD"], Mark: price, AsOf: time.Now()}))
				}
			}
			fill := func(qty string) {
				t.Helper()
				out, _, err := n.SubmitImmediate(ctx, node.NewMutationKey(), domain.Order{Account: "desk", ExternalID: domain.ExternalID("cover-" + qty), BaseAsset: "AAPL", QuoteAsset: "EUR", Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: qty, Price: "0.05"}, domain.MissingAccountReject, caller, nil)
				if err != nil || out.Status != domain.OrderStatusFilled {
					t.Fatalf("cover %+v %v", out, err)
				}
			}
			quote()
			fill("0.4")
			b, ok, err := r.GetBalance(ctx, "desk", "AAPL")
			must(t, "partial", err)
			if !ok || b.RealizedPnlHaltReason != domain.PnlHaltReasonMissingCostBasis || b.AverageEntryPrice != "2500" {
				t.Fatalf("partial unknown %+v", b)
			}
			scope := backup.Scope{Sections: []backup.Section{backup.SectionPositions}}
			archive, err := r.ExportBackup(ctx, scope)
			must(t, "archive", err)
			data, err := json.Marshal(archive)
			must(t, "encode", err)
			var decoded backup.Archive
			must(t, "decode", json.Unmarshal(data, &decoded))
			_, _, err = n.RestoreBackup(ctx, node.NewMutationKey(), decoded, backup.RestoreOptions{Scope: scope, Mode: backup.RestoreModeOverwrite}, caller)
			must(t, "restore unknown", err)
			if restart {
				must(t, "close", n.Close())
				n, r = newLocalNodeAt(t, path, fixture.build)
			}
			// Covering 0.4 leaves 0.05 * (1 - 0.4) = 0.03 EUR, still uncosted.
			b, ok, err = r.GetBalance(ctx, "desk", "AAPL")
			must(t, "restored unknown cost", err)
			if !ok || len(b.ShortProceeds) != 1 ||
				b.ShortProceeds[0].Currency != "EUR" || b.ShortProceeds[0].CostBasis != "" ||
				!number(t, b.ShortProceeds[0].Amount).Equal(number(t, "0.03")) ||
				b.AverageEntryPrice != "2500" || b.RealizedPnlHaltReason != domain.PnlHaltReasonMissingCostBasis {
				t.Fatalf("restored unknown proceeds %+v", b)
			}
			probe, err := n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", domain.AdjustmentRequest{
				Type: domain.AdjustmentTypeCorrection, Asset: "AAPL",
				ShortProceeds: &domain.ShortProceedsAdjustment{
					Currency: "EUR",
					Amount:   domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"},
				},
			}, domain.MissingAccountReject, caller, domain.MissingAssetReject)
			must(t, "probe running unknown cost", err)
			if probe.Accepted == nil || len(probe.Accepted.ShortProceeds) != 1 ||
				probe.Accepted.ShortProceeds[0].Currency != "EUR" || probe.Accepted.ShortProceeds[0].CostBasis != "" ||
				!number(t, probe.Accepted.ShortProceeds[0].Delta).IsZero() ||
				!number(t, probe.Accepted.ShortProceeds[0].Absolute).Equal(number(t, "0.03")) {
				t.Fatalf("running unknown proceeds %+v", probe.Accepted)
			}
			// The remaining 0.6 share holds 0.03 EUR costing 0.6 * 2500 = 1500 USD.
			router := restRouter(t, newOfficerService(t, n, nil, nil), nil)
			postProceeds(t, router, "desk", `{"type":"correction","asset":"AAPL","shortProceeds":{"currency":"EUR","amount":{"mode":"delta","value":"0"},"costBasis":"1500"}}`, "accepted")
			_, err = n.SetBalanceRealizedPnl(ctx, node.NewMutationKey(), "desk", "AAPL", "0", domain.MissingAccountReject, caller, domain.MissingAssetReject)
			must(t, "position pnl", err)
			accounts := backup.Scope{Sections: []backup.Section{backup.SectionAccountsGroups}}
			a, err := r.ExportBackup(ctx, accounts)
			must(t, "account archive", err)
			a.Data.Accounts[0].Pnl = "0"
			a.Data.Accounts[0].PnlHaltReason = ""
			_, _, err = n.RestoreBackup(ctx, node.NewMutationKey(), a, backup.RestoreOptions{Scope: accounts, Mode: backup.RestoreModeOverwrite}, caller)
			must(t, "account pnl", err)
			quote()
			fill("0.6")
			// -0.6 * (3000 - 2500) + (0.03 * 60000 - 1500) = -300 + 300 = 0.
			b, ok, err = r.GetBalance(ctx, "desk", "AAPL")
			must(t, "last cover", err)
			if ok && (b.RealizedPnlHaltReason != "" || b.RealizedPnl == "" || !number(t, b.RealizedPnl).IsZero()) {
				t.Fatalf("recovered position %+v", b)
			}
			account, ok, err := r.GetAccount(ctx, "desk")
			must(t, "account", err)
			if !ok || account.Pnl == "" || !number(t, account.Pnl).IsZero() || account.PnlHaltReason != "" {
				t.Fatalf("recovered account %+v", account)
			}
		})
	}
}

type proceedsCostFixture struct {
	n     node.Node
	r     store.RealmStore
	path  string
	ids   map[string]domain.EngineAssetID
	live  fw.Engine
	build fw.BuildFunc
}

func newProceedsCostFixture(t *testing.T) *proceedsCostFixture {
	t.Helper()
	ctx, caller := systemCtx(), auth.SystemCaller()
	f := &proceedsCostFixture{path: filepath.Join(t.TempDir(), "cost.db"), ids: map[string]domain.EngineAssetID{}}
	builder := engine.NewOpenPitEngineBuildFunc()
	f.build = func(snapshot fw.Snapshot) (fw.Engine, error) {
		live, err := builder(snapshot)
		if err == nil {
			f.live = live
		}
		return live, err
	}
	f.n, f.r = newLocalNodeAt(t, f.path, f.build)
	for _, code := range []string{"USD", "EUR", "AAPL"} {
		asset, err := f.n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: code}, caller)
		must(t, "asset", err)
		f.ids[code] = asset.EngineAssetID
	}
	account, err := f.n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk", Currency: "USD"}, caller, domain.MissingAssetReject)
	must(t, "account", err)
	if account.Pnl != "" {
		t.Fatalf("initial account pnl=%q", account.Pnl)
	}
	_, setSpotFundsLimitModeErr := f.n.SetSpotFundsLimitMode(ctx, node.NewMutationKey(), domain.SpotFundsLimitModeTrackOnly, caller)
	must(t, "mode", setSpotFundsLimitModeErr)
	return f
}

func (f *proceedsCostFixture) average(t *testing.T) string {
	t.Helper()
	ids := resolveProceedsIDs(t, f.live, []string{"USD", "EUR", "AAPL"}, []domain.AccountID{"desk"})
	zero := param.NewDeltaAdjustmentAmount(param.NewPositionSizeZero())
	op := balanceModel(t, ids.assets["AAPL"], model.AccountAdjustmentAmountValues{Balance: optional.Some(zero)}, optional.None[model.AccountAdjustmentShortProceeds]())
	batch, err := f.live.AsyncEngine().ApplyAccountAdjustment(systemCtx(), ids.accounts["desk"], []model.AccountAdjustment{op}).Await(systemCtx())
	must(t, "average probe", err)
	if batch.BatchError.IsSet() || len(batch.Outcomes) != 1 {
		t.Fatalf("average probe %+v", batch)
	}
	average, known := batch.Outcomes[0].Entry.AverageEntryPrice.Get()
	if !known {
		return ""
	}
	return average.String()
}

func TestProceedsCostOnlineRestore(t *testing.T) {
	fixture := newProceedsCostFixture(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	req := domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "AAPL", Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "-1"}, AverageEntryPrice: "100", ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "EUR", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "2"}, CostBasis: "2"}}
	_, err := fixture.n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", req, domain.MissingAccountReject, caller, domain.MissingAssetReject)
	must(t, "seed open row", err)
	scope := backup.Scope{Sections: []backup.Section{backup.SectionPositions}}
	archive, err := fixture.r.ExportBackup(ctx, scope)
	must(t, "export", err)
	archive.Data.Balances[0].RealizedPnlHaltReason = domain.PnlHaltReasonMissingCostBasis
	old := fixture.live
	result, _, err := fixture.n.RestoreBackup(ctx, node.NewMutationKey(), archive, backup.RestoreOptions{Scope: scope, Mode: backup.RestoreModeOverwrite}, caller)
	must(t, "restore halted average", err)
	if result.RestartRequired || old != fixture.live || fixture.average(t) != "100" {
		t.Fatalf("direct restore %+v average=%s", result, fixture.average(t))
	}
	for _, cost := range []string{"", "0", "-3", "-3.00"} {
		before := fixture.live
		current, err := fixture.r.ExportBackup(ctx, scope)
		must(t, "export cost", err)
		previous := current.Data.Balances[0].ShortProceeds[0].CostBasis
		current.Data.Balances[0].ShortProceeds[0].CostBasis = cost
		result, _, err := fixture.n.RestoreBackup(ctx, node.NewMutationKey(), current, backup.RestoreOptions{Scope: scope, Mode: backup.RestoreModeOverwrite}, caller)
		must(t, "cost-only restore", err)
		changed := previous == "" || cost == "" || !number(t, previous).Equal(number(t, cost))
		if result.RestartRequired != changed || (before != fixture.live) != changed {
			t.Fatalf("cost %q -> %q: %+v", previous, cost, result)
		}
		row, ok, err := fixture.r.GetBalance(ctx, "desk", "AAPL")
		must(t, "restored cost", err)
		if !ok || len(row.ShortProceeds) != 1 || row.ShortProceeds[0].CostBasis != cost || fixture.average(t) != "100" {
			t.Fatalf("restored %+v", row)
		}
	}
}

func TestProceedsCostSettlementRestart(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprint(restart), func(t *testing.T) {
			f := newProceedsCostFixture(t)
			ctx, caller := systemCtx(), auth.SystemCaller()
			gbp, err := f.n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: "GBP"}, caller)
			must(t, "GBP", err)
			f.ids["GBP"] = gbp.EngineAssetID
			adjust := func(req domain.AdjustmentRequest) {
				t.Helper()
				req.Type = domain.AdjustmentTypeCorrection
				_, err := f.n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", req, domain.MissingAccountReject, caller, domain.MissingAssetReject)
				must(t, "adjust", err)
			}
			adjust(domain.AdjustmentRequest{Asset: "AAPL", Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "-3"}, AverageEntryPrice: "100", ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "USD", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "60"}}})
			adjust(domain.AdjustmentRequest{Asset: "AAPL", ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "GBP", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "30"}, CostBasis: "30"}})
			adjust(domain.AdjustmentRequest{Asset: "EUR", Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "3"}, AverageEntryPrice: "90"})
			quote := func() {
				for code, price := range map[string]string{"AAPL": "90", "GBP": "2"} {
					must(t, "quote", f.n.CurrentMarketDataSink().Push(marketdata.QuoteUpdate{Base: f.ids[code], Quote: f.ids["USD"], Mark: price, AsOf: time.Now()}))
				}
			}
			sell := func(qty string) {
				t.Helper()
				out, _, err := f.n.SubmitImmediate(ctx, node.NewMutationKey(), domain.Order{Account: "desk", ExternalID: domain.ExternalID("settlement-" + qty), BaseAsset: "EUR", QuoteAsset: "AAPL", Side: domain.OrderSideSell, AmountKind: domain.OrderAmountKindQuantity, AmountValue: qty, Price: "1"}, domain.MissingAccountReject, caller, nil)
				if err != nil || out.Status != domain.OrderStatusFilled {
					t.Fatalf("settlement %+v: %v", out, err)
				}
			}
			quote()
			sell("1")
			// One third releases 10 GBP costing 10; 20 GBP costing 20 remain.
			row, ok, err := f.r.GetBalance(ctx, "desk", "AAPL")
			must(t, "partial settlement", err)
			if !ok || len(row.ShortProceeds) != 2 || row.ShortProceeds[0] != (domain.ShortProceeds{Currency: "GBP", Amount: "20", CostBasis: "20"}) {
				t.Fatalf("remaining proceeds %+v", row)
			}
			if restart {
				must(t, "close", f.n.Close())
				f.n, f.r = newLocalNodeAt(t, f.path, f.build)
			}
			quote()
			sell("2")
			// AAPL gains 3*(100-90) + (30*2-30) = 60. EUR exits at its 90 basis.
			row, ok, err = f.r.GetBalance(ctx, "desk", "AAPL")
			must(t, "last settlement", err)
			if !ok || row.RealizedPnlHaltReason != "" || !number(t, row.RealizedPnl).Equal(number(t, "60")) {
				t.Fatalf("settled row %+v", row)
			}
			account, ok, err := f.r.GetAccount(ctx, "desk")
			must(t, "settled account", err)
			if !ok || account.PnlHaltReason != "" || !number(t, account.Pnl).Equal(number(t, "60")) {
				t.Fatalf("settled account %+v", account)
			}
		})
	}
}

func TestProceedsCostRestoreTightenOnlyGuard(t *testing.T) {
	f := newProceedsCostFixture(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	req := domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "AAPL", Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "-1"}, AverageEntryPrice: "100", ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "EUR", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "2"}, CostBasis: "2"}}
	_, err := f.n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", req, domain.MissingAccountReject, caller, domain.MissingAssetReject)
	must(t, "position", err)
	_, _, err = f.n.PutRateLimit(ctx, node.NewMutationKey(), domain.LimitRate{Scope: domain.ScopeAccount, Account: "desk", MaxOrders: 10, Window: time.Minute, Mode: domain.RuleModeReject}, domain.LimitWriteAdd, domain.MissingAccountReject, caller, domain.MissingAssetReject)
	must(t, "rate limit", err)
	scope := backup.Scope{Sections: []backup.Section{backup.SectionPositions}}
	archive, err := f.r.ExportBackup(ctx, scope)
	must(t, "export", err)
	archive.Data.Balances[0].ShortProceeds[0].CostBasis = ""
	old := f.live
	agent := domain.Caller{Source: domain.SourceMCP, Principal: domain.PrincipalOperator}
	_, _, err = f.n.RestoreBackup(ctx, node.NewMutationKey(), archive, backup.RestoreOptions{Scope: scope, Mode: backup.RestoreModeOverwrite}, agent)
	if !errors.Is(err, domain.ErrLoosening) || old != f.live {
		t.Fatalf("agent cost restore: %v", err)
	}
	row, ok, err := f.r.GetBalance(ctx, "desk", "AAPL")
	must(t, "unchanged", err)
	if !ok || row.ShortProceeds[0].CostBasis != "2" {
		t.Fatalf("refused restore changed %+v", row)
	}
}
