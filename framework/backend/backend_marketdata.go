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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"time"

	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/health"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/node"
)

// MarketDataProvider is one built-in provider type the operator can configure.
type MarketDataProvider struct {
	Type  string
	Title string
}

// MarketDataInstrumentStatus is one configured instrument plus its latest quote
// snapshot, when one has been received. Stale is only true when both the source
// and instrument are enabled. UpdateInterval, when non-nil, is the elapsed time
// between the two most recent ticks of this instrument's quote, as observed by
// the running manager; it is nil until a second tick has arrived since the last
// (re)subscribe. SyntheticInverse is the currently applied post-restart state;
// InverseQuote is its derived display quote when the latest source quote has at
// least one invertible field.
type MarketDataInstrumentStatus struct {
	Instrument       domain.MarketDataInstrument
	Quote            *domain.MarketDataQuote
	InverseQuote     *domain.MarketDataQuote
	UpdateInterval   *time.Duration
	SyntheticInverse bool
	Stale            bool
}

// MarketDataInstanceStatus is one configured source, all of its instruments,
// and its current subscription state. State is one of "disabled", "pending",
// "ok", or "error" (empty when no runtime is wired); Error carries the short
// operator-facing message when State is "error". References is nil when the
// connector exposes no help links. VerifiesSymbols is true when the provider
// can check whether an external symbol exists in its catalogue. SearchesSymbols
// is true when the provider can search its catalogue for matching instruments.
type MarketDataInstanceStatus struct {
	Instance        domain.MarketDataInstance
	Instruments     []MarketDataInstrumentStatus
	References      *marketdata.ProviderReferences
	VerifiesSymbols bool
	SearchesSymbols bool
	State           string
	Error           string
	Diagnostics     []health.Diagnostic
}

// MarketDataStatus is the operator-facing market-data control-plane snapshot.
type MarketDataStatus struct {
	Providers        []MarketDataProvider
	Instances        []MarketDataInstanceStatus
	FreshnessSeconds int
	RestartRequired  bool
}

// ListMarketData returns configured providers, instances, instruments, and the
// latest quote snapshot for each configured instrument.
func (s *Service) ListMarketData(ctx context.Context) (MarketDataStatus, error) {
	s.marketDataMu.Lock()
	defer s.marketDataMu.Unlock()

	n := s.node
	instances, err := n.ListMarketDataInstances(ctx)
	if err != nil {
		return MarketDataStatus{}, fmt.Errorf("backend: list market-data instances: %w", err)
	}
	instrumentsByInstance := make(map[string][]domain.MarketDataInstrument, len(instances))
	configuredPairs := make(map[marketDataPairKey]struct{})
	for _, instance := range instances {
		instruments, err := n.ListMarketDataInstruments(ctx, instance.ExternalID)
		if err != nil {
			return MarketDataStatus{}, fmt.Errorf("backend: list market-data instruments: %w", err)
		}
		instrumentsByInstance[instance.ExternalID.String()] = instruments
		for _, instrument := range instruments {
			configuredPairs[newMarketDataPairKey(
				instrument.BaseAssetID, instrument.QuoteAssetID,
			)] = struct{}{}
		}
	}
	var runtimeStatuses map[string]marketdata.InstanceRuntimeStatus
	var appliedConfig map[string]marketdata.AppliedInstanceConfig
	if s.md != nil {
		runtimeStatuses = s.md.InstanceStatuses()
		appliedConfig = s.md.AppliedConfig()
	}

	var snapshots []marketdata.QuoteSnapshot
	if s.md != nil {
		snapshots = s.md.QuoteSnapshots()
	}
	quoteByInstrument := make(map[marketDataQuoteKey]domain.MarketDataQuote, len(snapshots))
	for _, snapshot := range snapshots {
		quoteByInstrument[marketDataKey(
			snapshot.Instance.String(),
			snapshot.ExternalSymbol,
			snapshot.BaseAssetID,
			snapshot.QuoteAssetID,
		)] = snapshot.MarketDataQuote
	}

	now := time.Now().UTC()
	statuses := make([]MarketDataInstanceStatus, 0, len(instances))
	currentConfig := make(map[string]marketdata.AppliedInstanceConfig, len(instances))
	for _, instance := range instances {
		instanceID := instance.ExternalID.String()
		instruments := instrumentsByInstance[instanceID]
		if instance.Enabled {
			currentConfig[instanceID] = marketDataAppliedConfig(
				instance, instruments, configuredPairs,
			)
		}
		instStatuses := make([]MarketDataInstrumentStatus, 0, len(instruments))
		for _, instrument := range instruments {
			var quotePtr *domain.MarketDataQuote
			// Configuration is authoritative for a BYO mark; an empty price
			// means there is no current quote even if memory still holds one.
			if instance.Provider == domain.MarketDataProviderBYO &&
				instrument.ManualPrice == "" {
				quotePtr = nil
			} else if quote, ok := quoteByInstrument[marketDataKey(
				instrument.Instance.String(), instrument.ExternalSymbol,
				instrument.BaseAssetID, instrument.QuoteAssetID,
			)]; ok {
				q := quote
				q.BaseAsset = instrument.BaseAsset
				q.QuoteAsset = instrument.QuoteAsset
				quotePtr = &q
			}
			stale := marketDataInstrumentStale(
				instance.Enabled, instrument, quotePtr, now,
			)
			syntheticInverse := marketDataSyntheticInverseApplied(
				appliedConfig[instanceID], instrument,
			)
			var interval *time.Duration
			if s.md != nil {
				if d, ok := s.md.QuoteUpdateInterval(
					instanceID, instrument.ExternalSymbol,
				); ok {
					interval = &d
				}
			}
			instStatuses = append(instStatuses, MarketDataInstrumentStatus{
				Instrument:       instrument,
				Quote:            quotePtr,
				InverseQuote:     marketDataInverseQuote(quotePtr, instrument, syntheticInverse),
				UpdateInterval:   interval,
				SyntheticInverse: syntheticInverse,
				Stale:            stale,
			})
		}
		rt := runtimeStatuses[instanceID]
		state, errMsg := marketDataInstanceState(instance, s.md, runtimeStatuses)
		statuses = append(statuses, MarketDataInstanceStatus{
			Instance:        instance,
			Instruments:     instStatuses,
			References:      rt.References,
			VerifiesSymbols: s.registry.VerifiesSymbols(instance.Provider),
			SearchesSymbols: s.registry.SearchesSymbols(instance.Provider),
			State:           state,
			Error:           errMsg,
			Diagnostics:     rt.Diagnostics,
		})
	}
	return MarketDataStatus{
		Providers:        s.marketDataProviders(),
		Instances:        statuses,
		FreshnessSeconds: int(MarketDataFreshnessTTL.Seconds()),
		RestartRequired:  marketDataRestartRequired(s.md, currentConfig, appliedConfig),
	}, nil
}

// RestartMarketData re-applies the market-data configuration by stopping and
// restarting the connector manager. With no runtime wired it is a no-op.
//
// It re-adopts the node's current engine sink and resolver before restarting.
// Lifecycle rebuilds and database reset replace that engine-specific adapter
// while the local node keeps one SDK market-data service alive until final
// shutdown. Re-adopting converges every feed-change path onto the current sink.
func (s *Service) RestartMarketData(ctx context.Context) error {
	s.marketDataMu.Lock()
	defer s.marketDataMu.Unlock()

	return s.restartMarketDataLocked()
}

// restartMarketDataLocked re-applies the current configuration while
// marketDataMu is held.
func (s *Service) restartMarketDataLocked() error {
	if s.md == nil {
		return nil
	}
	n := s.node
	s.md.Stop()
	return s.restoreMarketDataAfterBackup(n.CurrentMarketDataSink())
}

func (s *Service) restartMarketDataAfterDeleteLocked() error {
	if err := s.restartMarketDataLocked(); err != nil {
		return fmt.Errorf(
			"configuration deletion is durable; market-data feeds need attention: %w",
			err,
		)
	}
	return nil
}

// MarketDataSymbolVerification is the outcome of a one-shot symbol check for
// one instance. Supported is false when the instance's provider cannot verify
// symbols, in which case Exists and Suggestion are zero and the call still
// succeeds. Details carries optional provider metadata for the matched symbol.
// Suggestion is a case-folded catalogue variant when the symbol was not found
// as typed.
type MarketDataSymbolVerification struct {
	Supported  bool
	Exists     bool
	Suggestion string
	Details    string
}

// VerifyMarketDataSymbol checks whether externalSymbol exists on the identified
// instance's provider. It loads the instance config and runs a stateless probe
// (a fresh connector that is never subscribed), so live feeds are untouched. A
// provider that cannot verify symbols yields Supported=false with no error; an
// error is reserved for an unknown instance or a catalogue-fetch failure.
func (s *Service) VerifyMarketDataSymbol(
	ctx context.Context, id, externalSymbol string,
) (MarketDataSymbolVerification, error) {
	id = strings.TrimSpace(id)
	instanceID, err := domain.ParseExternalID(id)
	if err != nil {
		return MarketDataSymbolVerification{}, fmt.Errorf("market-data instance id: %w", err)
	}
	n := s.node
	instance, ok, err := n.GetMarketDataInstance(ctx, instanceID)
	if err != nil {
		return MarketDataSymbolVerification{}, fmt.Errorf("backend: get market-data instance: %w", err)
	}
	if !ok {
		return MarketDataSymbolVerification{}, fmt.Errorf("market-data instance %q: %w", id, domain.ErrNotFound)
	}
	result, supported, err := s.registry.VerifySymbol(ctx, instance, strings.TrimSpace(externalSymbol))
	if err != nil {
		// A verify reaches the external provider; a provider/transport failure is
		// an expected operational condition, not a server bug, so it is surfaced
		// as upstream (502 + plain message) rather than a 500.
		return MarketDataSymbolVerification{}, fmt.Errorf(
			"%w: verify market-data symbol: %v", domain.ErrUpstream, err)
	}
	return MarketDataSymbolVerification{
		Supported:  supported,
		Exists:     result.Exists,
		Suggestion: result.Suggestion,
		Details:    result.Details,
	}, nil
}

// MarketDataSymbolMatch is one contract a symbol resolve returned. Name is the
// provider long name when available (empty otherwise); the remaining fields
// carry the resolved contract specifics.
type MarketDataSymbolMatch struct {
	Symbol                       string
	Name                         string
	BaseAsset                    string
	QuoteAsset                   string
	SecType                      string
	Exchange                     string
	PrimaryExchange              string
	Currency                     string
	LastTradeDateOrContractMonth string
	Right                        string
	Multiplier                   string
	LocalSymbol                  string
	TradingClass                 string
	ConID                        string
	Strike                       string
}

// MarketDataSymbolSearch is the outcome of a symbol search for one instance.
// Supported is false when the instance's provider cannot search symbols, in
// which case Matches is empty and the call still succeeds.
type MarketDataSymbolSearch struct {
	Supported bool
	Matches   []MarketDataSymbolMatch
}

// MarketDataSymbolSearchInput carries the resolve criteria for one search: the
// typed Query (the symbol) plus the contract specifics that scope the resolve.
// Empty optional fields apply no constraint.
type MarketDataSymbolSearchInput struct {
	Query                        string
	SecType                      string
	Exchange                     string
	Currency                     string
	LastTradeDateOrContractMonth string
	Right                        string
	Strike                       string
}

// SearchMarketDataSymbols resolves the identified instance's provider catalogue
// for contracts matching the input criteria. It loads the instance config and
// runs a stateless probe (a fresh connector that is never subscribed), so live
// feeds are untouched. A provider that cannot search symbols yields
// Supported=false with no error; an error is reserved for an unknown instance or
// a transport failure. No matches is an empty slice with Supported=true.
func (s *Service) SearchMarketDataSymbols(
	ctx context.Context, id string, input MarketDataSymbolSearchInput,
) (MarketDataSymbolSearch, error) {
	id = strings.TrimSpace(id)
	instanceID, err := domain.ParseExternalID(id)
	if err != nil {
		return MarketDataSymbolSearch{}, fmt.Errorf("market-data instance id: %w", err)
	}
	n := s.node
	instance, ok, err := n.GetMarketDataInstance(ctx, instanceID)
	if err != nil {
		return MarketDataSymbolSearch{}, fmt.Errorf("backend: get market-data instance: %w", err)
	}
	if !ok {
		return MarketDataSymbolSearch{}, fmt.Errorf("market-data instance %q: %w", id, domain.ErrNotFound)
	}
	matches, supported, err := s.registry.SearchSymbols(ctx, instance, marketdata.SymbolSearchQuery{
		Query:                        strings.TrimSpace(input.Query),
		SecType:                      strings.TrimSpace(input.SecType),
		Exchange:                     strings.TrimSpace(input.Exchange),
		Currency:                     strings.TrimSpace(input.Currency),
		LastTradeDateOrContractMonth: strings.TrimSpace(input.LastTradeDateOrContractMonth),
		Right:                        strings.TrimSpace(input.Right),
		Strike:                       input.Strike,
	})
	if err != nil {
		// Like verify, a resolve hits the external provider; a provider/transport
		// failure is upstream (502 + plain message), not a 500.
		return MarketDataSymbolSearch{}, fmt.Errorf(
			"%w: search market-data symbols: %v", domain.ErrUpstream, err)
	}
	out := MarketDataSymbolSearch{Supported: supported}
	if len(matches) > 0 {
		out.Matches = make([]MarketDataSymbolMatch, 0, len(matches))
		for _, match := range matches {
			out.Matches = append(out.Matches, MarketDataSymbolMatch{
				Symbol:                       match.Symbol,
				Name:                         match.Name,
				BaseAsset:                    match.BaseAsset,
				QuoteAsset:                   match.QuoteAsset,
				SecType:                      match.SecType,
				Exchange:                     match.Exchange,
				PrimaryExchange:              match.PrimaryExchange,
				Currency:                     match.Currency,
				LastTradeDateOrContractMonth: match.LastTradeDateOrContractMonth,
				Right:                        match.Right,
				Multiplier:                   match.Multiplier,
				LocalSymbol:                  match.LocalSymbol,
				TradingClass:                 match.TradingClass,
				ConID:                        match.ConID,
				Strike:                       match.Strike,
			})
		}
	}
	return out, nil
}

// marketDataInstanceState resolves one instance's operator-facing state: a
// disabled instance is "disabled"; with no runtime wired the state is empty; an
// enabled instance the manager has applied reports the manager's state (and
// error message on error); an enabled instance the manager has not yet applied
// is "pending", signalling the operator must restart.
func marketDataInstanceState(
	instance domain.MarketDataInstance,
	md MarketDataRuntime,
	runtimeStatuses map[string]marketdata.InstanceRuntimeStatus,
) (string, string) {
	if !instance.Enabled {
		return "disabled", ""
	}
	if md == nil {
		return "", ""
	}
	status, ok := runtimeStatuses[instance.ExternalID.String()]
	if !ok {
		return "pending", ""
	}
	if status.State == marketdata.StateError {
		return status.State, status.Error
	}
	return status.State, ""
}

func marketDataAppliedConfig(
	instance domain.MarketDataInstance,
	instruments []domain.MarketDataInstrument,
	configuredPairs map[marketDataPairKey]struct{},
) marketdata.AppliedInstanceConfig {
	subs := make([]marketdata.Subscription, 0, len(instruments))
	for _, instrument := range instruments {
		if !instrument.Enabled {
			continue
		}
		_, reverseConfigured := configuredPairs[newMarketDataPairKey(
			instrument.QuoteAssetID, instrument.BaseAssetID,
		)]
		subs = append(subs, marketdata.Subscription{
			External:         instrument.ExternalSymbol,
			Base:             instrument.BaseAssetID,
			Quote:            instrument.QuoteAssetID,
			SyntheticInverse: !reverseConfigured,
		})
	}
	return marketdata.AppliedInstanceConfig{
		Provider:      instance.Provider,
		Subscriptions: subs,
	}
}

type marketDataPairKey struct {
	base  domain.EngineAssetID
	quote domain.EngineAssetID
}

func newMarketDataPairKey(
	base, quote domain.EngineAssetID,
) marketDataPairKey {
	return marketDataPairKey{base: base, quote: quote}
}

func marketDataSyntheticInverseApplied(
	applied marketdata.AppliedInstanceConfig,
	instrument domain.MarketDataInstrument,
) bool {
	for _, sub := range applied.Subscriptions {
		if sub.External == instrument.ExternalSymbol &&
			sub.Base == instrument.BaseAssetID &&
			sub.Quote == instrument.QuoteAssetID {
			return sub.SyntheticInverse
		}
	}
	return false
}

func marketDataInverseQuote(
	quote *domain.MarketDataQuote,
	instrument domain.MarketDataInstrument,
	syntheticInverse bool,
) *domain.MarketDataQuote {
	if quote == nil || !syntheticInverse {
		return nil
	}
	inverted, ok := marketdata.InverseQuote(*quote, instrument)
	if !ok {
		return nil
	}
	return &inverted
}

func marketDataRestartRequired(
	md MarketDataRuntime,
	current, applied map[string]marketdata.AppliedInstanceConfig,
) bool {
	if md == nil {
		return false
	}
	if len(current) != len(applied) {
		return true
	}
	for id, currentConfig := range current {
		appliedConfig, ok := applied[id]
		if !ok {
			return true
		}
		if currentConfig.Provider != appliedConfig.Provider {
			return true
		}
		if !sameMarketDataSubscriptions(
			currentConfig.Subscriptions, appliedConfig.Subscriptions,
		) {
			return true
		}
	}
	return false
}

func sameMarketDataSubscriptions(a, b []marketdata.Subscription) bool {
	if len(a) != len(b) {
		return false
	}
	left := marketDataSubscriptionKeys(a)
	right := marketDataSubscriptionKeys(b)
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

type marketDataSubscriptionKey struct {
	external  string
	base      domain.EngineAssetID
	quote     domain.EngineAssetID
	synthetic bool
}

func marketDataSubscriptionKeys(
	subs []marketdata.Subscription,
) []marketDataSubscriptionKey {
	keys := make([]marketDataSubscriptionKey, 0, len(subs))
	for _, sub := range subs {
		keys = append(keys, marketDataSubscriptionKey{
			external: sub.External, base: sub.Base, quote: sub.Quote,
			synthetic: sub.SyntheticInverse,
		})
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].external != keys[j].external {
			return keys[i].external < keys[j].external
		}
		if keys[i].base != keys[j].base {
			return keys[i].base < keys[j].base
		}
		if keys[i].quote != keys[j].quote {
			return keys[i].quote < keys[j].quote
		}
		return !keys[i].synthetic && keys[j].synthetic
	})
	return keys
}

// CreateMarketDataInstance validates and persists one source instance. The
// operator may supply the instance's external id, which is used verbatim and
// must be canonical; a duplicate is rejected by the store with
// domain.ErrAlreadyExists. When the id is omitted (zero) the store mints one. The
// persisted instance is returned with its external id populated.
func (s *Service) CreateMarketDataInstance(
	ctx context.Context, instance domain.MarketDataInstance,
) (domain.MarketDataInstance, error) {
	s.marketDataMu.Lock()
	defer s.marketDataMu.Unlock()

	instance.Provider = strings.TrimSpace(instance.Provider)
	instance.Label = strings.TrimSpace(instance.Label)
	instance.Credentials = strings.TrimSpace(instance.Credentials)
	title, ok := s.marketDataProviderTitle(instance.Provider)
	if !ok {
		return domain.MarketDataInstance{},
			fmt.Errorf("market-data provider %q: %w", instance.Provider, domain.ErrInvalid)
	}
	if instance.Label == "" {
		instance.Label = title
	}
	n := s.node
	instances, err := n.ListMarketDataInstances(ctx)
	if err != nil {
		return domain.MarketDataInstance{}, fmt.Errorf("backend: list market-data instances: %w", err)
	}
	if marketDataLabelTaken(instances, instance.Label) {
		return domain.MarketDataInstance{},
			fmt.Errorf("market-data source label %q: %w", instance.Label, domain.ErrAlreadyExists)
	}
	if err := s.validateMarketDataSettingsRequest(instance.Provider, instance.Credentials); err != nil {
		return domain.MarketDataInstance{}, err
	}
	if err := validateMarketDataInstance(s.registry, instance); err != nil {
		return domain.MarketDataInstance{}, err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return domain.MarketDataInstance{}, err
	}
	return n.CreateMarketDataInstance(ctx, node.NewMutationKey(), instance, caller)
}

// SetMarketDataInstanceEnabled toggles one source instance.
func (s *Service) SetMarketDataInstanceEnabled(
	ctx context.Context, id string, enabled bool,
) error {
	s.marketDataMu.Lock()
	defer s.marketDataMu.Unlock()

	instanceID, err := domain.ParseExternalID(strings.TrimSpace(id))
	if err != nil {
		return fmt.Errorf("market-data instance id: %w", err)
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	return s.node.SetMarketDataInstanceEnabled(
		ctx, node.NewMutationKey(), instanceID, enabled, caller,
	)
}

// UpdateMarketDataInstanceSettings validates and persists editable source
// settings. Empty values in the credentials update preserve existing keys so
// the UI can submit blank password fields without fetching stored secrets.
func (s *Service) UpdateMarketDataInstanceSettings(
	ctx context.Context, id, label, credentials string,
) error {
	s.marketDataMu.Lock()
	defer s.marketDataMu.Unlock()

	label = strings.TrimSpace(label)
	credentials = strings.TrimSpace(credentials)
	instanceID, err := domain.ParseExternalID(strings.TrimSpace(id))
	if err != nil {
		return fmt.Errorf("market-data instance id: %w", err)
	}
	n := s.node
	instance, ok, err := n.GetMarketDataInstance(ctx, instanceID)
	if err != nil {
		return fmt.Errorf("backend: get market-data instance: %w", err)
	}
	if !ok {
		return fmt.Errorf("market-data instance %q: %w", id, domain.ErrNotFound)
	}
	if label == "" {
		label = instance.Label
	}
	instances, err := n.ListMarketDataInstances(ctx)
	if err != nil {
		return fmt.Errorf("backend: list market-data instances: %w", err)
	}
	if marketDataLabelTakenExcept(instances, instanceID, label) {
		return fmt.Errorf("market-data source label %q: %w", label, domain.ErrAlreadyExists)
	}
	existing := instance.Credentials
	if (instance.Provider == domain.MarketDataProviderIB || instance.Provider == domain.MarketDataProviderBybit) &&
		strings.TrimSpace(existing) == "null" && credentials != "" {
		existing = ""
	}
	credentials, err = normalizeCredentialNames(existing, credentials)
	if err != nil {
		return err
	}
	if err := s.validateMarketDataSettingsRequest(instance.Provider, credentials); err != nil {
		return err
	}
	mergedCredentials, err := mergeMarketDataCredentials(existing, credentials)
	if err != nil {
		return err
	}
	if instance.Provider == domain.MarketDataProviderOpenAlgo {
		urlChanged, wsURLChanged, hasAPIKey, err := openAlgoAddressChanges(instance.Credentials, mergedCredentials, credentials)
		if err != nil {
			return err
		}
		if (urlChanged || wsURLChanged) && !hasAPIKey {
			return domain.NewValidationError("/apiKey", "required",
				"openalgo: a changed url or wsUrl requires apiKey; Officer does not send a stored key to a new address")
		}
	}
	instance.Label = label
	instance.Credentials = mergedCredentials
	if err := validateMarketDataInstance(s.registry, instance); err != nil {
		return err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	return n.UpdateMarketDataInstanceSettings(
		ctx, node.NewMutationKey(), instanceID, instance.Label, instance.Credentials, caller,
	)
}

// DeleteMarketDataInstance removes one source instance and its feed-owned
// instruments and quotes.
func (s *Service) DeleteMarketDataInstance(
	ctx context.Context, id string,
) error {
	s.marketDataMu.Lock()
	defer s.marketDataMu.Unlock()

	instanceID, err := domain.ParseExternalID(strings.TrimSpace(id))
	if err != nil {
		return fmt.Errorf("market-data instance id: %w", err)
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	return s.node.DeleteMarketDataInstance(ctx, node.NewMutationKey(), instanceID, caller)
}

// UpsertMarketDataInstrument validates and persists one instrument mapping,
// then publishes its operator-set manual state into the running instance. A
// non-empty BYO mark is pushed once; clearing that mark removes the direct and
// applied synthetic quotes online. Streaming providers and unapplied topology
// changes remain no-ops until their explicit manager restart.
func (s *Service) UpsertMarketDataInstrument(
	ctx context.Context, instrument domain.MarketDataInstrument,
	missingAsset domain.MissingAssetPolicy,
) error {
	s.marketDataMu.Lock()
	defer s.marketDataMu.Unlock()

	instrument.ExternalSymbol = strings.TrimSpace(instrument.ExternalSymbol)
	instrument.BaseAsset = strings.TrimSpace(instrument.BaseAsset)
	instrument.QuoteAsset = strings.TrimSpace(instrument.QuoteAsset)
	instrument.ManualPrice = strings.TrimSpace(instrument.ManualPrice)
	if err := domain.ValidateMarketDataInstrument(instrument); err != nil {
		return err
	}
	n := s.node
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	if err := n.UpsertMarketDataInstrument(ctx, node.NewMutationKey(), instrument, caller, missingAsset); err != nil {
		return err
	}
	if s.md != nil {
		ctx = context.WithoutCancel(ctx)
		stored, err := n.ListMarketDataInstruments(ctx, instrument.Instance)
		if err != nil {
			return fmt.Errorf("list persisted market-data instrument: %w", err)
		}
		found := false
		for _, candidate := range stored {
			if candidate.ExternalSymbol == instrument.ExternalSymbol {
				instrument = candidate
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf(
				"persisted market-data instrument %q not found: %w",
				instrument.ExternalSymbol, domain.ErrNotFound,
			)
		}
		if err := s.md.PushManual(ctx, instrument.Instance.String(), instrument); err != nil {
			return fmt.Errorf(
				"market-data instrument configuration saved; live manual update pending reconciliation: %w",
				err,
			)
		}
	}
	return nil
}

// SetMarketDataInstrumentEnabled toggles one instrument mapping.
func (s *Service) SetMarketDataInstrumentEnabled(
	ctx context.Context, instanceID, externalSymbol string, enabled bool,
) error {
	s.marketDataMu.Lock()
	defer s.marketDataMu.Unlock()

	externalSymbol = strings.TrimSpace(externalSymbol)
	instance, err := domain.ParseExternalID(strings.TrimSpace(instanceID))
	if err != nil {
		return fmt.Errorf("market-data instrument: %w", err)
	}
	if externalSymbol == "" {
		return fmt.Errorf("market-data instrument: %w", domain.ErrInvalid)
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	return s.node.SetMarketDataInstrumentEnabled(
		ctx, node.NewMutationKey(), instance, externalSymbol, enabled, caller,
	)
}

// DeleteMarketDataInstrument removes one instrument mapping.
func (s *Service) DeleteMarketDataInstrument(
	ctx context.Context, instanceID, externalSymbol string,
) error {
	s.marketDataMu.Lock()
	defer s.marketDataMu.Unlock()

	externalSymbol = strings.TrimSpace(externalSymbol)
	instance, err := domain.ParseExternalID(strings.TrimSpace(instanceID))
	if err != nil {
		return fmt.Errorf("market-data instrument: %w", err)
	}
	if externalSymbol == "" {
		return fmt.Errorf("market-data instrument: %w", domain.ErrInvalid)
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	return s.node.DeleteMarketDataInstrument(
		ctx, node.NewMutationKey(), instance, externalSymbol, caller,
	)
}

func (s *Service) marketDataProviders() []MarketDataProvider {
	providers := s.registry.List()
	out := make([]MarketDataProvider, 0, len(providers))
	for _, provider := range providers {
		out = append(out, MarketDataProvider{
			Type:  provider.Type,
			Title: provider.Title,
		})
	}
	return out
}

func (s *Service) marketDataProviderTitle(typ string) (string, bool) {
	for _, provider := range s.marketDataProviders() {
		if typ == provider.Type {
			return provider.Title, true
		}
	}
	return "", false
}

func marketDataLabelTaken(instances []domain.MarketDataInstance, label string) bool {
	label = strings.TrimSpace(label)
	for _, instance := range instances {
		if strings.EqualFold(strings.TrimSpace(instance.Label), label) {
			return true
		}
	}
	return false
}

func marketDataLabelTakenExcept(
	instances []domain.MarketDataInstance, id domain.ExternalID, label string,
) bool {
	label = strings.TrimSpace(label)
	for _, instance := range instances {
		if instance.ExternalID == id {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(instance.Label), label) {
			return true
		}
	}
	return false
}

func normalizeCredentialNames(existing, update string) (string, error) {
	if strings.TrimSpace(update) == "" {
		return update, nil
	}
	var stored, incoming map[string]any
	if strings.TrimSpace(existing) != "" {
		if err := decodeCredentialsJSON(existing, &stored); err != nil || stored == nil {
			return "", fmt.Errorf("market-data stored credentials are not a JSON object")
		}
	}
	if err := decodeCredentialsJSON(update, &incoming); err != nil || incoming == nil {
		return "", fmt.Errorf("market-data credentials: %w", domain.ErrInvalid)
	}
	normalized := make(map[string]any, len(incoming))
	for key, value := range incoming {
		for other := range incoming {
			if other != key && strings.EqualFold(other, key) {
				return "", fmt.Errorf("duplicate setting names: %w", domain.ErrInvalid)
			}
		}
		name := key
		for existingName := range stored {
			if strings.EqualFold(existingName, key) && (name == key || existingName < name) {
				name = existingName
			}
		}
		if _, exact := stored[key]; exact {
			name = key
		}
		normalized[name] = value
	}
	out, err := json.Marshal(normalized)
	return string(out), err
}

func mergeMarketDataCredentials(existing, update string) (string, error) {
	existing = strings.TrimSpace(existing)
	update = strings.TrimSpace(update)
	if update == "" {
		return existing, nil
	}
	merged := make(map[string]any)
	if existing != "" {
		if err := decodeCredentialsJSON(existing, &merged); err != nil || merged == nil {
			return "", fmt.Errorf("market-data stored credentials are not a JSON object")
		}
	}
	var incoming map[string]any
	if err := decodeCredentialsJSON(update, &incoming); err != nil {
		return "", fmt.Errorf("market-data credentials: %w", domain.ErrInvalid)
	}
	for key, value := range incoming {
		if _, exists := merged[key]; exists {
			if text, ok := value.(string); ok && strings.TrimSpace(text) == "" {
				continue
			}
		}
		for name := range merged {
			if name != key && strings.EqualFold(name, key) {
				delete(merged, name)
			}
		}
		merged[key] = value
	}
	if len(merged) == 0 {
		return "", nil
	}
	out, err := json.Marshal(merged)
	if err != nil {
		return "", fmt.Errorf("market-data credentials: %w", err)
	}
	return string(out), nil
}

func openAlgoAddressChanges(stored, merged, update string) (urlChanged, wsURLChanged, hasAPIKey bool, err error) {
	var storedValues, mergedValues map[string]any
	if err := decodeCredentialsJSON(stored, &storedValues); err != nil {
		return false, false, false, fmt.Errorf("openalgo stored credentials: %w", domain.ErrInvalid)
	}
	if err := decodeCredentialsJSON(merged, &mergedValues); err != nil {
		return false, false, false, fmt.Errorf("openalgo merged credentials: %w", domain.ErrInvalid)
	}
	for _, values := range []map[string]any{storedValues, mergedValues} {
		for _, key := range []string{"url", "wsUrl"} {
			if value, ok := values[key].(string); ok {
				values[key] = strings.TrimSpace(value)
			}
		}
	}
	urlChanged = !reflect.DeepEqual(storedValues["url"], mergedValues["url"])
	wsURLChanged = !reflect.DeepEqual(storedValues["wsUrl"], mergedValues["wsUrl"])
	if !urlChanged && !wsURLChanged {
		return false, false, false, nil
	}
	var incoming map[string]any
	if err := decodeCredentialsJSON(update, &incoming); err != nil {
		return false, false, false, fmt.Errorf("openalgo credentials: %w", domain.ErrInvalid)
	}
	apiKey, ok := incoming["apiKey"].(string)
	return urlChanged, wsURLChanged, ok && strings.TrimSpace(apiKey) != "", nil
}

// decodeCredentialsJSON decodes raw as exactly one JSON object, as strictly as
// json.Unmarshal, but keeps numbers as json.Number: a float64 round trip
// would rewrite an integer above 2^53 that the merge must carry unchanged.
func decodeCredentialsJSON(raw string, out *map[string]any) error {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("credentials continue after the JSON value")
	}
	if *out == nil {
		return errors.New("credentials must be a JSON object")
	}
	return nil
}

// MarketDataSettings reports non-secret settings safe to display in edit
// forms: IB host, port, clientId, marketDataType and contracts, Bybit category,
// OpenAlgo url and wsUrl, and OANDA accountID and environment. It is nil for
// any other provider and when the stored credentials are not a JSON object
// or hold no such settings.
func MarketDataSettings(instance domain.MarketDataInstance) map[string]any {
	credentials := credentialsObject(instance.Credentials)
	if len(credentials) == 0 {
		return nil
	}
	settings := make(map[string]any)
	switch instance.Provider {
	case domain.MarketDataProviderIB:
		copyStringSetting(settings, credentials, "host")
		copyNumberSetting(settings, credentials, "port")
		copyNumberSetting(settings, credentials, "clientId")
		copyStringSetting(settings, credentials, "marketDataType")
		copyObjectSetting(settings, credentials, "contracts")
	case domain.MarketDataProviderBybit:
		copyStringSetting(settings, credentials, "category")
	case domain.MarketDataProviderOpenAlgo:
		copyStringSetting(settings, credentials, "url")
		copyStringSetting(settings, credentials, "wsUrl")
	case domain.MarketDataProviderOANDA:
		copyStringSetting(settings, credentials, "accountID")
		copyStringSetting(settings, credentials, "environment")
	}
	if len(settings) == 0 {
		return nil
	}
	return settings
}

func credentialsObject(raw string) map[string]any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var credentials map[string]any
	if err := json.Unmarshal([]byte(raw), &credentials); err != nil {
		return nil
	}
	return credentials
}

func copyStringSetting(dst, src map[string]any, key string) {
	value, ok := src[key].(string)
	if ok && strings.TrimSpace(value) != "" {
		dst[key] = value
	}
}

func copyNumberSetting(dst, src map[string]any, key string) {
	value, ok := src[key].(float64)
	if ok {
		dst[key] = value
	}
}

// copyObjectSetting copies a non-empty nested object/map value verbatim. It is
// used for non-secret structured settings (the IB contract overrides), which
// carry no credentials.
func copyObjectSetting(dst, src map[string]any, key string) {
	if v, ok := src[key].(map[string]any); ok && len(v) > 0 {
		dst[key] = v
	}
}

// MarketDataSecrets reports which secret credentials a market-data source
// stores, by name and never by value: the Alpaca apiKey and apiSecret, the
// OANDA and Finnhub token, and the OpenAlgo apiKey. It is nil for any other
// provider, whose credentials it never reads, and when the stored credentials
// are empty or hold no secret. It fails only when the credentials of one of
// those four providers are not a JSON object.
func MarketDataSecrets(instance domain.MarketDataInstance) (map[string]bool, error) {
	switch instance.Provider {
	case domain.MarketDataProviderAlpaca, domain.MarketDataProviderOANDA,
		domain.MarketDataProviderFinnhub, domain.MarketDataProviderOpenAlgo:
	default:
		// A provider without a secret may store any valid JSON, such
		// as null, so its credentials are never read.
		return nil, nil
	}
	raw := strings.TrimSpace(instance.Credentials)
	if raw == "" {
		return nil, nil
	}
	var credentials map[string]any
	// The decode error stays unwrapped: it can quote part of a
	// credential value.
	if err := decodeCredentialsJSON(raw, &credentials); err != nil {
		return nil, fmt.Errorf("stored market-data credentials are not a JSON object")
	}
	secrets := make(map[string]bool)
	switch instance.Provider {
	case domain.MarketDataProviderAlpaca:
		secrets["apiKey"] = stringCredentialPresent(credentials, "apiKey")
		secrets["apiSecret"] = stringCredentialPresent(credentials, "apiSecret")
	case domain.MarketDataProviderOANDA, domain.MarketDataProviderFinnhub:
		secrets["token"] = stringCredentialPresent(credentials, "token")
	case domain.MarketDataProviderOpenAlgo:
		secrets["apiKey"] = stringCredentialPresent(credentials, "apiKey")
	}
	if !holdsSecret(secrets) {
		return nil, nil
	}
	return secrets, nil
}

// stringCredentialPresent reports whether the credential under key is a
// non-blank string.
func stringCredentialPresent(credentials map[string]any, key string) bool {
	value, ok := credentials[key].(string)
	return ok && strings.TrimSpace(value) != ""
}

func validateMarketDataInstance(registry *marketdata.Registry, instance domain.MarketDataInstance) error {
	if err := domain.ValidateMarketDataInstance(instance); err != nil {
		return err
	}
	return ValidateMarketDataProvider(registry, instance)
}

// ValidateMarketDataProvider checks the provider and its credentials by
// constructing and closing the connector before it starts a subscription.
func ValidateMarketDataProvider(
	registry *marketdata.Registry, instance domain.MarketDataInstance,
) error {
	if !registry.Known(instance.Provider) {
		return fmt.Errorf("market-data provider %q: %w", instance.Provider, domain.ErrInvalid)
	}
	if err := registry.Validate(instance); err != nil {
		return fmt.Errorf("market-data credentials: %v: %w", err, domain.ErrInvalid)
	}
	return nil
}

func marketDataInstrumentStale(
	instanceEnabled bool,
	instrument domain.MarketDataInstrument,
	quote *domain.MarketDataQuote,
	now time.Time,
) bool {
	if !instanceEnabled || !instrument.Enabled {
		return false
	}
	if quote == nil {
		return true
	}
	return marketdata.QuoteStale(quote.AsOf, now)
}

type marketDataQuoteKey struct {
	instanceID string
	external   string
	base       domain.EngineAssetID
	quote      domain.EngineAssetID
}

func marketDataKey(
	instanceID, externalSymbol string,
	base, quote domain.EngineAssetID,
) marketDataQuoteKey {
	return marketDataQuoteKey{
		instanceID: instanceID,
		external:   externalSymbol,
		base:       base,
		quote:      quote,
	}
}

func (s *Service) validateMarketDataSettingsRequest(provider, credentials string) error {
	if p, ok := s.registry.Lookup(provider); ok && p.ValidateSettings != nil && strings.TrimSpace(credentials) != "" {
		if err := p.ValidateSettings(credentials); err != nil {
			return fmt.Errorf("market-data settings: %v: %w", err, domain.ErrInvalid)
		}
	}
	return nil
}
