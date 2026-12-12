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

package backend

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/node"
	fwsigning "go.openpit.dev/officer/framework/signing"
	"go.openpit.dev/officer/framework/trading"
)

const (
	backupRestoreBaseAssetID  domain.EngineAssetID = 101
	backupRestoreQuoteAssetID domain.EngineAssetID = 202
)

type backupRestoreTestNode struct {
	node.Node

	instances          []domain.MarketDataInstance
	instruments        []domain.MarketDataInstrument
	removeAfterRestore bool

	// restoreCalls, restoredArchive and restoredOpts record what RestoreBackup
	// actually received, so tests can assert the routed call rather than infer
	// it.
	exportCalls     int
	restoreCalls    int
	restoredArchive backup.Archive
	restoredOpts    backup.RestoreOptions
	operationCalls  *[]string
	restoreSummary  backup.RestoreSummary
	restoreErr      error
	resetErr        error
}

func (n *backupRestoreTestNode) ExportBackup(
	context.Context, node.MutationKey, backup.Scope, domain.Caller,
) (backup.Archive, error) {
	n.exportCalls++
	return backup.Archive{}, nil
}

func TestBackupNonReleaseBuild(t *testing.T) {
	for _, nonRelease := range []bool{false, true} {
		t.Run(fmt.Sprintf("non-release=%t", nonRelease), func(t *testing.T) {
			n := &backupRestoreTestNode{}
			var options []Option
			if nonRelease {
				options = append(options, WithNonReleaseBuild())
			}
			svc, err := New(n, nil, nil, func([]byte, domain.Order) (string, error) {
				return "", nil
			}, options...)
			if err != nil {
				t.Fatal(err)
			}
			archive, _, err := svc.ExportBackup(systemCtx(), backup.Scope{All: true})
			if err != nil {
				t.Fatal(err)
			}
			if n.exportCalls != 1 || archive.Manifest.NonRelease != nonRelease {
				t.Fatalf("export calls=%d, non-release=%t, want %t", n.exportCalls, archive.Manifest.NonRelease, nonRelease)
			}
			archive.Manifest.Source = "test"
			archive.CredentialForm = backup.CredentialFormPlaintext
			_, err = svc.RestoreBackup(systemCtx(), archive, backup.RestoreOptions{
				Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite,
			})
			if err != nil {
				t.Fatal(err)
			}
			if n.restoreCalls != 1 || n.restoredOpts.DisableTradingConnections != nonRelease {
				t.Fatalf("restore calls=%d, disable trading=%t, want %t", n.restoreCalls, n.restoredOpts.DisableTradingConnections, nonRelease)
			}
		})
	}
}

func TestBackupEntriesRejectInvalidScopeBeforeWork(t *testing.T) {
	for _, tc := range []struct {
		name, pointer, constraint, message string
		scope                              backup.Scope
	}{
		{"unknown", "/scope/sections/0", "enum", `unknown backup section "unknown"`,
			backup.Scope{Sections: []backup.Section{"unknown"}}},
		{"mixed", "/scope/sections/1", "enum", `unknown backup section "unknown"`,
			backup.Scope{Sections: []backup.Section{backup.SectionAccountsGroups, "unknown"}}},
		{"all with unknown", "/scope/sections/0", "enum", `unknown backup section "unknown"`,
			backup.Scope{All: true, Sections: []backup.Section{"unknown"}}},
		{"empty", "/scope", "required", "scope must include all or at least one section", backup.Scope{}},
		{"blank only", "/scope", "required", "scope must include all or at least one section",
			backup.Scope{Sections: []backup.Section{"", " \t "}}},
	} {
		for _, operation := range []string{"backup", "restore"} {
			t.Run(tc.name+"/"+operation, func(t *testing.T) {
				svc, n, md := newBackupRestoreTestService(t, false)
				var calls []string
				n.operationCalls = &calls
				svc.trading = &backupTradingRuntime{calls: &calls}
				signer := &backupRestoreTestSigner{}
				svc.signer = signer
				var err error
				if operation == "backup" {
					_, _, err = svc.ExportBackup(context.Background(), tc.scope)
				} else {
					archive, opts := backupRestoreTestArchive("101")
					archive.Manifest.Source = ""
					opts.Scope = tc.scope
					_, err = svc.RestoreBackup(systemCtx(), archive, opts)
				}
				if n.exportCalls != 0 || n.restoreCalls != 0 || len(calls) != 0 ||
					md.stops != 0 || md.restarts != 0 || len(md.pushed) != 0 || signer.reloads != 0 {
					t.Fatalf("refused %s did work: export=%d restore=%d calls=%v market-data=%+v reloads=%d",
						operation, n.exportCalls, n.restoreCalls, calls, md, signer.reloads)
				}
				message := tc.message
				if tc.constraint == "required" {
					message = operation + " " + message
				}
				if !errors.Is(err, domain.ErrInvalid) || err.Error() != message ||
					domain.ValidationPointer(err) != tc.pointer || domain.ValidationConstraint(err) != tc.constraint {
					t.Fatalf("%s error = %v at %q (%s), want %q at %q (%s)", operation, err,
						domain.ValidationPointer(err), domain.ValidationConstraint(err), message, tc.pointer, tc.constraint)
				}
			})
		}
	}
}

func (n *backupRestoreTestNode) ListMarketDataInstances(
	context.Context,
) ([]domain.MarketDataInstance, error) {
	return append([]domain.MarketDataInstance(nil), n.instances...), nil
}

func (n *backupRestoreTestNode) ListMarketDataInstruments(
	_ context.Context,
	instance domain.ExternalID,
) ([]domain.MarketDataInstrument, error) {
	var instruments []domain.MarketDataInstrument
	for _, instrument := range n.instruments {
		if instrument.Instance == instance {
			instruments = append(instruments, instrument)
		}
	}
	return instruments, nil
}

func (n *backupRestoreTestNode) RestoreBackup(
	_ context.Context, _ node.MutationKey,
	archive backup.Archive,
	opts backup.RestoreOptions,
	_ domain.Caller,
) (backup.RestoreSummary, marketdata.Sink, error) {
	if n.operationCalls != nil {
		*n.operationCalls = append(*n.operationCalls, "node.restore")
	}
	if n.restoreErr != nil {
		return backup.RestoreSummary{}, nil, n.restoreErr
	}
	if opts.ValidateMarketDataInstance != nil {
		for _, archived := range archive.Data.MarketDataInstances {
			if err := opts.ValidateMarketDataInstance(domain.MarketDataInstance{
				ExternalID: archived.ExternalID, Provider: archived.Provider,
				Label: archived.Label, Credentials: string(archived.Credentials),
				Enabled: archived.Enabled,
			}); err != nil {
				return backup.RestoreSummary{}, nil, fmt.Errorf(
					"store: restore market-data instance %q: %w",
					archived.ExternalID, err,
				)
			}
		}
	}
	n.restoreCalls++
	n.restoredArchive = archive
	n.restoredOpts = opts
	if n.removeAfterRestore {
		n.instruments = nil
		return backup.RestoreSummary{}, nil, nil
	}
	for _, archived := range archive.Data.MarketDataInstruments {
		for i := range n.instruments {
			stored := &n.instruments[i]
			if stored.Instance != archived.Instance ||
				stored.ExternalSymbol != archived.ExternalSymbol {
				continue
			}
			stored.BaseAsset = archived.BaseAsset
			stored.QuoteAsset = archived.QuoteAsset
			stored.ManualPrice = archived.ManualPrice
			stored.Enabled = archived.Enabled
		}
	}
	return n.restoreSummary, nil, nil
}

func (n *backupRestoreTestNode) ResetDatabase(
	context.Context, node.MutationKey, domain.Caller,
) (marketdata.Sink, error) {
	if n.operationCalls != nil {
		*n.operationCalls = append(*n.operationCalls, "node.reset")
	}
	return nil, n.resetErr
}

type backupRestoreTestRuntime struct {
	MarketDataRuntime

	stops    int
	restarts int
	pushed   []domain.MarketDataInstrument
}

type backupTradingRuntime struct {
	TradingRuntime

	calls      *[]string
	restartErr error
	providers  []trading.Provider
}

func (r *backupTradingRuntime) Providers() []trading.Provider {
	return r.providers
}

func (r *backupTradingRuntime) Stop() {
	*r.calls = append(*r.calls, "trading.stop")
}

func (r *backupTradingRuntime) Restart() error {
	*r.calls = append(*r.calls, "trading.restart")
	return r.restartErr
}

type backupRestoreTestConnector struct{}

type backupRestoreTestSigner struct {
	fwsigning.Service
	reloads   int
	reloadErr error
}

func (s *backupRestoreTestSigner) Reload(context.Context) error {
	s.reloads++
	return s.reloadErr
}

func (backupRestoreTestConnector) Subscribe(
	context.Context, []marketdata.Subscription,
) (<-chan marketdata.QuoteUpdate, error) {
	updates := make(chan marketdata.QuoteUpdate)
	close(updates)
	return updates, nil
}

func (backupRestoreTestConnector) Close() {}

func (r *backupRestoreTestRuntime) Stop() {
	r.stops++
}

func (r *backupRestoreTestRuntime) Restart() error {
	r.restarts++
	return nil
}

func (r *backupRestoreTestRuntime) UseSink(marketdata.Sink) error {
	return nil
}

func (r *backupRestoreTestRuntime) PushManual(
	_ context.Context,
	_ string,
	instrument domain.MarketDataInstrument,
) error {
	r.pushed = append(r.pushed, instrument)
	return nil
}

func newBackupRestoreTestService(
	t *testing.T,
	removeAfterRestore bool,
) (*Service, *backupRestoreTestNode, *backupRestoreTestRuntime) {
	t.Helper()
	instance := domain.MarketDataInstance{
		ExternalID: "manual-feed",
		Provider:   domain.MarketDataProviderBYO,
		Enabled:    true,
	}
	n := &backupRestoreTestNode{
		instances: []domain.MarketDataInstance{instance},
		instruments: []domain.MarketDataInstrument{{
			Instance:       instance.ExternalID,
			ExternalSymbol: "AAPL-USD",
			BaseAsset:      "AAPL",
			QuoteAsset:     "USD",
			BaseAssetID:    backupRestoreBaseAssetID,
			QuoteAssetID:   backupRestoreQuoteAssetID,
			ManualPrice:    "100",
			Enabled:        true,
		}},
		removeAfterRestore: removeAfterRestore,
	}
	md := &backupRestoreTestRuntime{}
	registry := marketdata.NewRegistry()
	if err := registry.Register(marketdata.Provider{
		Type:  domain.MarketDataProviderBYO,
		Title: "BYO",
		Build: func(domain.MarketDataInstance) (marketdata.Connector, error) {
			return backupRestoreTestConnector{}, nil
		},
	}); err != nil {
		t.Fatalf("register BYO provider: %v", err)
	}
	// New guarantees signer is never a nil interface; a literal built here has
	// to uphold that invariant itself.
	return &Service{
		node:     n,
		md:       md,
		registry: registry,
		signer:   fwsigning.ServiceOrUnavailable(nil),
		scope:    EveryAccount{},
	}, n, md
}

func newBackupTradingLifecycleService(
	n *backupRestoreTestNode, tradingRuntime TradingRuntime,
) *Service {
	return &Service{
		node:     n,
		trading:  tradingRuntime,
		registry: marketdata.NewRegistry(),
		signer:   fwsigning.ServiceOrUnavailable(nil),
		scope:    EveryAccount{},
	}
}

func TestRestoreBackupStopsAndRestartsTradingRuntime(t *testing.T) {
	t.Parallel()
	restoreFailure := errors.New("test restore failure")
	restartFailure := errors.New("test trading restart failure")

	for _, test := range []struct {
		name        string
		restoreErr  error
		restartErr  error
		withRuntime bool
		wantCalls   []string
	}{
		{
			name:        "success",
			withRuntime: true,
			wantCalls:   []string{"trading.stop", "node.restore", "trading.restart"},
		},
		{
			name:        "restart failure after success",
			restartErr:  restartFailure,
			withRuntime: true,
			wantCalls:   []string{"trading.stop", "node.restore", "trading.restart"},
		},
		{
			name:        "restore failure",
			restoreErr:  restoreFailure,
			withRuntime: true,
			wantCalls:   []string{"trading.stop", "node.restore", "trading.restart"},
		},
		{
			name:        "restart failure after restore failure",
			restoreErr:  restoreFailure,
			restartErr:  restartFailure,
			withRuntime: true,
			wantCalls:   []string{"trading.stop", "node.restore", "trading.restart"},
		},
		{
			name:      "no runtime",
			wantCalls: []string{"node.restore"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var calls []string
			n := &backupRestoreTestNode{
				operationCalls: &calls,
				restoreErr:     test.restoreErr,
				restoreSummary: backup.RestoreSummary{
					TradingCredentialsUnavailable: []string{"Alpaca paper"},
				},
			}
			var runtime TradingRuntime
			if test.withRuntime {
				runtime = &backupTradingRuntime{
					calls: &calls, restartErr: test.restartErr,
				}
			}
			svc := newBackupTradingLifecycleService(n, runtime)
			archive := backupRestoreSourceArchive("trading lifecycle test")
			summary, err := svc.RestoreBackup(systemCtx(), archive, backup.RestoreOptions{
				Scope: backup.Scope{Sections: []backup.Section{backup.SectionTrading}},
				Mode:  backup.RestoreModeOverwrite,
			})
			if test.restoreErr != nil {
				if !errors.Is(err, test.restoreErr) {
					t.Fatalf("RestoreBackup error = %v, want %v", err, test.restoreErr)
				}
			} else {
				if test.restartErr == nil && err != nil {
					t.Fatalf("RestoreBackup: %v", err)
				}
				if !reflect.DeepEqual(
					summary.TradingCredentialsUnavailable, []string{"Alpaca paper"},
				) {
					t.Fatalf("trading credential summary = %+v", summary)
				}
			}
			if test.restartErr != nil && !errors.Is(err, test.restartErr) {
				t.Fatalf("RestoreBackup error = %v, want restart error %v", err, test.restartErr)
			}
			if !reflect.DeepEqual(calls, test.wantCalls) {
				t.Fatalf("calls = %v, want %v", calls, test.wantCalls)
			}
		})
	}
}

func TestRestoreBackupInstallsTradingProviderFeeAccountLookup(t *testing.T) {
	t.Parallel()

	lookupFor := func(runtime TradingRuntime) func(string) (bool, error) {
		t.Helper()
		n := &backupRestoreTestNode{}
		svc := newBackupTradingLifecycleService(n, runtime)
		if _, err := svc.RestoreBackup(
			systemCtx(), backupRestoreSourceArchive("fee lookup test"),
			backup.RestoreOptions{Scope: backup.Scope{Sections: []backup.Section{backup.SectionAuditLog}}, Mode: backup.RestoreModeOverwrite},
		); err != nil {
			t.Fatalf("RestoreBackup: %v", err)
		}
		if n.restoredOpts.TradingProviderRequiresFeeAccount == nil {
			t.Fatal("restore reached the node without the provider fee-account lookup")
		}
		return n.restoredOpts.TradingProviderRequiresFeeAccount
	}

	var calls []string
	lookup := lookupFor(&backupTradingRuntime{
		calls: &calls,
		providers: []trading.Provider{
			{Type: "fees", Title: "Fees", UnlinkedFees: true},
			{Type: "linked", Title: "Linked"},
		},
	})
	for provider, want := range map[string]bool{"fees": true, "linked": false} {
		if got, err := lookup(provider); err != nil || got != want {
			t.Fatalf("lookup(%q) = %v, %v; want %v", provider, got, err, want)
		}
	}
	if _, err := lookup("unknown"); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("lookup(unknown) error = %v, want ErrInvalid", err)
	}

	lookup = lookupFor(nil)
	if _, err := lookup("fees"); !errors.Is(err, domain.ErrNotImplemented) {
		t.Fatalf("lookup without trading runtime error = %v, want ErrNotImplemented", err)
	}
}

func TestResetDatabaseStopsAndRestartsTradingRuntime(t *testing.T) {
	t.Parallel()
	resetFailure := errors.New("test reset failure")
	restartFailure := errors.New("test trading restart failure")

	for _, test := range []struct {
		name        string
		resetErr    error
		restartErr  error
		withRuntime bool
		wantCalls   []string
	}{
		{
			name:        "success",
			withRuntime: true,
			wantCalls:   []string{"trading.stop", "node.reset", "trading.restart"},
		},
		{
			name:        "restart failure after success",
			restartErr:  restartFailure,
			withRuntime: true,
			wantCalls:   []string{"trading.stop", "node.reset", "trading.restart"},
		},
		{
			name:        "reset failure",
			resetErr:    resetFailure,
			withRuntime: true,
			wantCalls:   []string{"trading.stop", "node.reset", "trading.restart"},
		},
		{
			name:        "restart failure after reset failure",
			resetErr:    resetFailure,
			restartErr:  restartFailure,
			withRuntime: true,
			wantCalls:   []string{"trading.stop", "node.reset", "trading.restart"},
		},
		{
			name:      "no runtime",
			wantCalls: []string{"node.reset"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var calls []string
			n := &backupRestoreTestNode{operationCalls: &calls, resetErr: test.resetErr}
			var runtime TradingRuntime
			if test.withRuntime {
				runtime = &backupTradingRuntime{
					calls: &calls, restartErr: test.restartErr,
				}
			}
			svc := newBackupTradingLifecycleService(n, runtime)
			err := svc.ResetDatabase(systemCtx())
			if test.resetErr != nil {
				if !errors.Is(err, test.resetErr) {
					t.Fatalf("ResetDatabase error = %v, want %v", err, test.resetErr)
				}
			} else if test.restartErr == nil && err != nil {
				t.Fatalf("ResetDatabase: %v", err)
			}
			if test.restartErr != nil && !errors.Is(err, test.restartErr) {
				t.Fatalf("ResetDatabase error = %v, want restart error %v", err, test.restartErr)
			}
			if !reflect.DeepEqual(calls, test.wantCalls) {
				t.Fatalf("calls = %v, want %v", calls, test.wantCalls)
			}
		})
	}
}

func backupRestoreTestArchive(
	manualPrice string,
) (backup.Archive, backup.RestoreOptions) {
	archive := backup.Archive{
		CredentialForm: backup.CredentialFormPlaintext,
		Manifest: backup.Manifest{
			Source:   "test",
			Sections: []backup.Section{backup.SectionMarketData},
		},
		Data: backup.Data{
			MarketDataInstances: []backup.MarketDataInstance{{
				ExternalID: "manual-feed",
				Provider:   domain.MarketDataProviderBYO,
				Enabled:    true,
			}},
			MarketDataInstruments: []backup.MarketDataInstrument{{
				Instance:       "manual-feed",
				ExternalSymbol: "AAPL-USD",
				BaseAsset:      "AAPL",
				QuoteAsset:     "USD",
				ManualPrice:    manualPrice,
				Enabled:        true,
			}},
		},
	}
	opts := backup.RestoreOptions{
		Scope: backup.Scope{
			Sections: []backup.Section{backup.SectionMarketData},
		},
		Mode: backup.RestoreModeOverwrite,
	}
	return archive, opts
}

func TestRestoreBackupInstallsRegistryBackedMarketDataValidator(t *testing.T) {
	t.Parallel()

	svc, _, _ := newBackupRestoreTestService(t, false)
	archive, opts := backupRestoreTestArchive("100")
	archive.Data.MarketDataInstances[0].Provider = "unknown"

	_, err := svc.RestoreBackup(systemCtx(), archive, opts)
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("RestoreBackup error = %v, want ErrInvalid", err)
	}
	for _, want := range []string{"manual-feed", `provider "unknown"`} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("RestoreBackup error = %q, want context %q", err, want)
		}
	}
}

func TestRestoreBackupRegistryRejectedInstanceFailsRestore(t *testing.T) {
	t.Parallel()

	svc, _, _ := newBackupRestoreTestService(t, false)
	provider, _ := svc.registry.Lookup(domain.MarketDataProviderBYO)
	provider.Build = func(instance domain.MarketDataInstance) (marketdata.Connector, error) {
		if instance.Credentials == `{"token":"reject"}` {
			return nil, errors.New("rejected provider credentials")
		}
		return backupRestoreTestConnector{}, nil
	}
	if err := svc.registry.Register(provider); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	archive, opts := backupRestoreTestArchive("100")
	archive.Data.MarketDataInstances[0].Credentials = []byte(`{"token":"reject"}`)

	_, err := svc.RestoreBackup(systemCtx(), archive, opts)
	if !errors.Is(err, domain.ErrInvalid) ||
		!strings.Contains(err.Error(), "rejected provider credentials") {
		t.Fatalf("RestoreBackup error = %v, want provider credential rejection", err)
	}
}

func TestRestoreBackupRejectsMissingOrUnknownCredentialFormBeforeNode(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		form string
	}{
		{name: "missing"},
		{name: "unknown", form: "future"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			svc, n, _ := newBackupRestoreTestService(t, false)
			archive, opts := backupRestoreTestArchive("100")
			archive.CredentialForm = test.form
			if _, err := svc.RestoreBackup(systemCtx(), archive, opts); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("RestoreBackup credential form %q = %v, want ErrInvalid", test.form, err)
			}
			if n.restoreCalls != 0 {
				t.Fatalf("restore reached node with credential form %q", test.form)
			}
		})
	}
}

func TestRestoreBackupReloadsSignerFromCommittedStore(t *testing.T) {
	t.Parallel()

	svc, _, _ := newBackupRestoreTestService(t, false)
	signer := &backupRestoreTestSigner{}
	svc.signer = signer
	archive, opts := backupRestoreTestArchive("100")
	if _, err := svc.RestoreBackup(systemCtx(), archive, opts); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	if signer.reloads != 1 {
		t.Fatalf("signer reloads = %d, want 1", signer.reloads)
	}
}

func TestRestoreBackupManualPricePushesCommittedInstrument(t *testing.T) {
	t.Parallel()

	svc, _, md := newBackupRestoreTestService(t, false)
	archive, opts := backupRestoreTestArchive("125.5")
	if _, err := svc.RestoreBackup(systemCtx(), archive, opts); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	assertBackupRestoreManualPush(t, md, "125.5")
}

func TestRestoreBackupManualPriceClearPushesCommittedInstrument(t *testing.T) {
	t.Parallel()

	svc, _, md := newBackupRestoreTestService(t, false)
	archive, opts := backupRestoreTestArchive("")
	if _, err := svc.RestoreBackup(systemCtx(), archive, opts); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	assertBackupRestoreManualPush(t, md, "")
}

func TestRestoreBackupMissingCommittedManualInstrumentFails(t *testing.T) {
	t.Parallel()

	svc, _, md := newBackupRestoreTestService(t, true)
	archive, opts := backupRestoreTestArchive("125.5")
	_, err := svc.RestoreBackup(systemCtx(), archive, opts)
	if err == nil || errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("RestoreBackup error = %v, want internal error", err)
	}
	if !strings.Contains(
		err.Error(),
		"backup restored; live manual market-data update pending reconciliation",
	) {
		t.Fatalf("RestoreBackup error = %q, want reconciliation warning", err)
	}
	if len(md.pushed) != 0 {
		t.Fatalf("manual pushes = %d, want 0", len(md.pushed))
	}
}

func TestRestoreBackupTopologyChangeRestartsWithoutManualPush(t *testing.T) {
	t.Parallel()

	svc, _, md := newBackupRestoreTestService(t, false)
	archive, opts := backupRestoreTestArchive("125.5")
	archive.Data.MarketDataInstruments[0].BaseAsset = "MSFT"
	if _, err := svc.RestoreBackup(systemCtx(), archive, opts); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	if md.stops != 1 || md.restarts != 1 {
		t.Fatalf("stop=%d restart=%d, want 1 each", md.stops, md.restarts)
	}
	if len(md.pushed) != 0 {
		t.Fatalf("manual pushes = %d, want 0", len(md.pushed))
	}
}

func TestRestoreBackupReloadFailureStillRestartsMarketData(t *testing.T) {
	t.Parallel()

	svc, _, md := newBackupRestoreTestService(t, false)
	reloadErr := errors.New("test signer reload failure")
	svc.signer = &backupRestoreTestSigner{reloadErr: reloadErr}
	archive, opts := backupRestoreTestArchive("125.5")
	archive.Data.MarketDataInstruments[0].BaseAsset = "MSFT"

	_, err := svc.RestoreBackup(systemCtx(), archive, opts)
	if !errors.Is(err, reloadErr) {
		t.Fatalf("RestoreBackup error = %v, want signer reload failure", err)
	}
	if md.stops != 1 || md.restarts != 1 {
		t.Fatalf("stop=%d restart=%d, want 1 each", md.stops, md.restarts)
	}
}

func assertBackupRestoreManualPush(
	t *testing.T,
	md *backupRestoreTestRuntime,
	wantPrice string,
) {
	t.Helper()
	if md.stops != 0 || md.restarts != 0 {
		t.Fatalf("stop=%d restart=%d, want 0 each", md.stops, md.restarts)
	}
	if len(md.pushed) != 1 {
		t.Fatalf("manual pushes = %d, want 1", len(md.pushed))
	}
	got := md.pushed[0]
	if got.BaseAssetID != backupRestoreBaseAssetID ||
		got.QuoteAssetID != backupRestoreQuoteAssetID {
		t.Fatalf(
			"pushed asset ids = (%d, %d), want (%d, %d)",
			got.BaseAssetID, got.QuoteAssetID,
			backupRestoreBaseAssetID, backupRestoreQuoteAssetID,
		)
	}
	if got.ManualPrice != wantPrice {
		t.Fatalf("pushed manual price = %q, want %q", got.ManualPrice, wantPrice)
	}
}

// backupRestoreSourceArchive builds an archive carrying only a manifest
// source, with no data rows and no restore options scope. The restore options
// used alongside it in these tests never set Scope, so the market-data
// restore plan is never engaged regardless of the source value under test.
func backupRestoreSourceArchive(source string) backup.Archive {
	return backup.NewArchive(
		time.Date(2026, 6, 22, 10, 0, 0, 0, time.UTC),
		source,
		backup.RealmLabel{Code: "test"},
		backup.Scope{All: true},
		backup.Data{},
		backup.CredentialFormPlaintext,
	)
}

// TestRestoreBackupRejectsUnmeaningfulManifestSource covers Source values that
// carry no meaningful content: the Go zero value (what an archive missing the
// JSON member or carrying it as "" both decode to - the two collapse to the
// same value once past JSON decoding, unlike at the HTTP layer) and a
// whitespace-only value, which would otherwise satisfy a naive Source == ""
// check.
func TestRestoreBackupRejectsUnmeaningfulManifestSource(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		source string
	}{
		{name: "absent/empty", source: ""},
		{name: "whitespace only", source: "   \t  "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			svc, n, _ := newBackupRestoreTestService(t, false)
			archive := backupRestoreSourceArchive(tt.source)
			_, err := svc.RestoreBackup(systemCtx(), archive,
				backup.RestoreOptions{Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite})
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("RestoreBackup error = %v, want ErrInvalid", err)
			}
			if !strings.Contains(err.Error(), "backup manifest source is required") {
				t.Fatalf("RestoreBackup error = %q, want it to name the missing source",
					err)
			}
			if n.restoreCalls != 0 {
				t.Fatalf("restore reached the node with an unmeaningful source")
			}
		})
	}
}

// TestRestoreBackupPassesManifestSourceThroughUnchanged asserts the emptiness
// check trims only for the test: a manifest source padded with whitespace
// must reach the store exactly as it arrived, not normalized.
func TestRestoreBackupPassesManifestSourceThroughUnchanged(t *testing.T) {
	t.Parallel()

	const source = "  raw test source  "
	svc, n, _ := newBackupRestoreTestService(t, false)
	archive := backupRestoreSourceArchive(source)
	if _, err := svc.RestoreBackup(systemCtx(), archive,
		backup.RestoreOptions{Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite}); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	if n.restoreCalls != 1 {
		t.Fatalf("restore calls = %d, want 1", n.restoreCalls)
	}
	if n.restoredArchive.Manifest.Source != source {
		t.Fatalf("restored manifest source = %q, want %q (verbatim)",
			n.restoredArchive.Manifest.Source, source)
	}
}
