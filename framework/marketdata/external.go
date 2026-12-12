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

package marketdata

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/health"
	"go.openpit.dev/officer/framework/secret"
	"go.openpit.dev/officer/internal/backoff"
)

// ExternalFeed describes the host's transport for a shared quote source.
// Configure reads and validates the endpoint and credentials from the instance,
// without connecting. The host owns the protocol and which endpoints are allowed.
// Its diagnostics and catalogue errors must be safe to display to operators.
type ExternalFeed struct {
	Type            string
	Title           string
	VerifiesSymbols bool
	SearchesSymbols bool
	Configure       func(domain.MarketDataInstance) (FeedSource, error)
}

// FeedSource opens one subscription at the configured address. A successful
// open means the upstream accepted the subscription. Close the channel on
// disconnect and release the attempt's resources when its context ends.
// Catalogue operations use fresh sources and must not require a live stream.
// Errors must be safe to display; the host redacts configured credentials.
// Report the cause of a disconnect before closing the quote channel.
type FeedSource interface {
	Open(context.Context, []Subscription, health.DiagnosticReporter) (<-chan QuoteUpdate, error)
	Diagnosable
	SilenceTolerant
}

// Provider returns an optional registry entry. Local providers remain available.
func (f ExternalFeed) Provider() Provider {
	return Provider{Type: f.Type, Title: f.Title, VerifiesSymbols: f.VerifiesSymbols, SearchesSymbols: f.SearchesSymbols, Build: f.build}
}

func (f ExternalFeed) build(instance domain.MarketDataInstance) (Connector, error) {
	if f.Configure == nil {
		return nil, errors.New("external feed: missing configuration function")
	}
	source, err := f.Configure(instance)
	if err != nil {
		return nil, fmt.Errorf("configure external feed: %w", err)
	}
	if source == nil {
		return nil, errors.New("external feed: no source")
	}
	credentials := instance.Credentials
	if strings.TrimSpace(credentials) == "" {
		credentials = "{}"
	}
	_, redact, err := secret.CredentialRedactor(credentials)
	if err != nil {
		return nil, err
	}
	c := &externalConnector{FeedSource: source, redact: redact.Replace}
	verify, canVerify := source.(SymbolVerifier)
	search, canSearch := source.(SymbolSearcher)
	if (f.VerifiesSymbols && !canVerify) || (f.SearchesSymbols && !canSearch) {
		return nil, errors.New("external feed: missing declared catalogue capability")
	}
	switch {
	case f.VerifiesSymbols && f.SearchesSymbols:
		return struct {
			*externalConnector
			SymbolVerifier
			SymbolSearcher
		}{c, verify, search}, nil
	case f.VerifiesSymbols:
		return struct {
			*externalConnector
			SymbolVerifier
		}{c, verify}, nil
	case f.SearchesSymbols:
		return struct {
			*externalConnector
			SymbolSearcher
		}{c, search}, nil
	default:
		return c, nil
	}
}

type externalConnector struct {
	FeedSource
	redact     func(string) string
	status     health.StatusReporter
	diagnostic health.DiagnosticReporter
	mu         sync.Mutex
	closed     bool
	cancel     context.CancelFunc
	wg         sync.WaitGroup
}

func (c *externalConnector) SetStatusReporter(report health.StatusReporter) { c.status = report }
func (c *externalConnector) SetDiagnosticReporter(report health.DiagnosticReporter) {
	c.diagnostic = report
}

func (c *externalConnector) Subscribe(ctx context.Context, subs []Subscription) (<-chan QuoteUpdate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.cancel != nil {
		return nil, errors.New("external feed: connector closed or already subscribed")
	}
	if len(subs) == 0 {
		return nil, errors.New("external feed: at least one instrument is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	run, cancel := context.WithCancel(ctx)
	c.cancel = cancel
	out := make(chan QuoteUpdate)
	active := slices.Clone(subs)
	c.wg.Go(func() {
		defer close(out)
		backoff.RunStream(run, time.Second, 30*time.Second, backoff.Sleep,
			func() (bool, error) { return c.stream(run, active, out) },
			func(err error) {
				if c.diagnostic != nil {
					c.diagnostic(health.Redact(health.Diagnostic{Level: health.DiagError, Code: health.CodeConnectionError, Kind: health.DiagKindEnvironment, Title: "External feed disconnected", Detail: err.Error()}, c.redact))
				}
				if c.status != nil {
					c.status(false, "External feed disconnected")
				}
			},
		)
	})
	return out, nil
}

func (c *externalConnector) Close() {
	c.mu.Lock()
	c.closed = true
	if c.cancel != nil {
		c.cancel()
	}
	c.mu.Unlock()
	c.wg.Wait()
}

func (c *externalConnector) stream(parent context.Context, subs []Subscription, out chan<- QuoteUpdate) (bool, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var causeMu sync.Mutex
	var disconnectCause string
	quotes, err := c.Open(ctx, slices.Clone(subs), func(d health.Diagnostic) {
		if d.Code == health.CodeConnectionError && d.Detail != "" {
			causeMu.Lock()
			disconnectCause = d.Detail
			causeMu.Unlock()
		}
		if c.diagnostic != nil && ctx.Err() == nil {
			c.diagnostic(health.Redact(d, c.redact))
		}
	})
	if err != nil {
		return false, fmt.Errorf("external feed: subscription failed: %w", err)
	}
	if quotes == nil {
		return false, errors.New("external feed: subscription channel missing")
	}
	if c.status != nil {
		c.status(true, "")
	}
	delivered := false
	for {
		select {
		case <-ctx.Done():
			return delivered, ctx.Err()
		case update, ok := <-quotes:
			if !ok {
				causeMu.Lock()
				cause := disconnectCause
				causeMu.Unlock()
				if cause != "" {
					return delivered, fmt.Errorf("external feed: stream closed: %s", cause)
				}
				return delivered, errors.New("external feed: stream closed")
			}
			select {
			case out <- update:
				delivered = true
			case <-ctx.Done():
				return delivered, ctx.Err()
			}
		}
	}
}
