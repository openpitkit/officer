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
	"fmt"
	"sort"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/marketdata"
)

// Provider describes a connector factory and its destination capabilities.
// Setting names must differ by more than case.
type Provider struct {
	ExecutionPolicy bool
	VolumeOrders    bool
	Type            string
	Title           string
	VenueAccounts   bool
	// UnlinkedFees means fees arrive without an order link and need a fee account.
	UnlinkedFees bool
	// LiveOnly means the provider supports live mode only; zero allows both modes.
	// Create refuses paper for such a provider, and its Build must also refuse a paper
	// connection because restored or stored connections do not pass through create.
	LiveOnly        bool
	VerifiesSymbols bool
	SearchesSymbols bool
	Build           func(BuildContext) (Connector, error)
}

// QuoteSource supplies the runtime's current market-data snapshots.
type QuoteSource interface {
	QuoteSnapshots() []marketdata.QuoteSnapshot
}

// TestExecutionStore supplies asset identities and validated connection policies.
type TestExecutionStore interface {
	GetAsset(context.Context, string) (domain.Asset, bool, error)
	GetTestExecutionPolicy(context.Context, domain.ExternalID) (domain.TestExecutionPolicyState, error)
}

// BuildContext carries the connection and its runtime dependencies to a factory.
type BuildContext struct {
	Connection domain.TradingConnection
	Quotes     QuoteSource
	Store      TestExecutionStore
	// Schedule uses the host's shared scheduler for process-local deadlines.
	Schedule func(context.Context, time.Time, func(time.Time)) (func() bool, error)
}

// Registry maps provider types to factories. Register providers before use;
// registration is not concurrent with runtime operations.
type Registry struct{ providers map[string]Provider }

// NewRegistry creates an empty provider registry.
func NewRegistry() *Registry { return &Registry{providers: make(map[string]Provider)} }

// Register adds a provider with a unique type and a required builder.
func (r *Registry) Register(p Provider) error {
	if r == nil || p.Type == "" || p.Build == nil {
		return fmt.Errorf("trading: provider type and builder required")
	}
	if r.providers == nil {
		r.providers = make(map[string]Provider)
	}
	if _, exists := r.providers[p.Type]; exists {
		return fmt.Errorf("trading: provider %q is already registered", p.Type)
	}
	r.providers[p.Type] = p
	return nil
}

// Lookup returns a provider by type.
func (r *Registry) Lookup(typ string) (Provider, bool) {
	if r == nil {
		return Provider{}, false
	}
	p, ok := r.providers[typ]
	return p, ok
}

// Providers returns the registered providers sorted by Type.
func (r *Registry) Providers() []Provider {
	providers := make([]Provider, 0, len(r.providers))
	for _, provider := range r.providers {
		providers = append(providers, provider)
	}
	sort.Slice(providers, func(i, j int) bool { return providers[i].Type < providers[j].Type })
	return providers
}

// Build constructs one connection's connector without subscribing.
func (r *Registry) Build(ctx BuildContext) (Connector, error) {
	p, ok := r.Lookup(ctx.Connection.Provider)
	if !ok {
		return nil, fmt.Errorf("trading: unknown provider %q: %w", ctx.Connection.Provider, domain.ErrInvalid)
	}
	c, err := p.Build(ctx)
	if err != nil {
		return nil, fmt.Errorf("trading: build connector: %w", err)
	}
	if c == nil {
		return nil, fmt.Errorf("trading: provider %q returned no connector", p.Type)
	}
	return c, nil
}

// VerifySymbol uses a fresh connector and always closes it. supported=false
// means the connector does not implement SymbolVerifier.
func (r *Registry) VerifySymbol(ctx context.Context, build BuildContext, external string) (SymbolVerification, bool, error) {
	c, err := r.Build(build)
	if err != nil {
		return SymbolVerification{}, false, err
	}
	defer c.Close()
	v, ok := c.(SymbolVerifier)
	if !ok {
		return SymbolVerification{}, false, nil
	}
	result, err := v.VerifySymbol(ctx, external)
	return result, true, err
}

// CheckAccount uses a fresh connector and reports supported=false when the
// provider does not implement account checking.
func (r *Registry) CheckAccount(ctx context.Context, build BuildContext) (AccountInfo, bool, error) {
	c, err := r.Build(build)
	if err != nil {
		return AccountInfo{}, false, err
	}
	defer c.Close()
	checker, ok := c.(AccountChecker)
	if !ok {
		return AccountInfo{}, false, nil
	}
	result, err := checker.CheckAccount(ctx)
	return result, true, err
}

// SearchSymbols uses a fresh connector and reports supported=false when the
// provider does not implement symbol search.
func (r *Registry) SearchSymbols(ctx context.Context, build BuildContext, query string) ([]SymbolMatch, bool, error) {
	c, err := r.Build(build)
	if err != nil {
		return nil, false, err
	}
	defer c.Close()
	searcher, ok := c.(SymbolSearcher)
	if !ok {
		return nil, false, nil
	}
	result, err := searcher.SearchSymbols(ctx, query)
	return result, true, err
}

// SupportsExecutionPolicy resolves only explicitly registered provider capabilities.
func (r *Registry) SupportsExecutionPolicy(provider string) (bool, error) {
	p, ok := r.Lookup(provider)
	if !ok {
		return false, fmt.Errorf("trading: provider %q: %w", provider, domain.ErrTradingProviderUnavailable)
	}
	return p.ExecutionPolicy, nil
}
