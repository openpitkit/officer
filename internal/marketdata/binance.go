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
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"go.openpit.dev/officer/framework/health"
	fwmarketdata "go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/internal/backoff"
	"go.openpit.dev/officer/internal/binance"
	"go.openpit.dev/officer/internal/vendorhttp"
)

const (
	binanceStreamBaseURL   = "wss://data-stream.binance.vision/stream"
	binanceExchangeInfoURL = binance.DataURL + binance.ExchangeInfoPath
	binanceDiagnoseTimeout = 10 * time.Second
	binanceReadLimit       = 64 << 10

	defaultBinanceReconnectMin = 250 * time.Millisecond
	defaultBinanceReconnectMax = 5 * time.Second
	defaultBinanceReadTimeout  = 30 * time.Second
)

type binanceConnector struct {
	retainedSpotPrices
	dial         func(context.Context, string) (binanceConn, error)
	sleep        func(context.Context, time.Duration) error
	fetchSymbols func(ctx context.Context) (map[string]symbolAssets, error)
	report       health.StatusReporter
	diagReport   health.DiagnosticReporter
	reconnectMin time.Duration
	reconnectMax time.Duration
	readTimeout  time.Duration

	// subs is the full normalized subscription set Diagnose reads from the
	// watchdog goroutine. Subscribe assigns it before starting run, so Diagnose
	// observes a stable slice; runtime filtering must not mutate this backing
	// array.
	subs []binanceSubscription

	active  binanceConn
	closing bool
	cancel  context.CancelFunc
	mu      sync.Mutex
	wg      sync.WaitGroup
}

type binanceConn interface {
	Read(context.Context) ([]byte, error)
	Close(websocket.StatusCode, string) error
}

type liveBinanceConn struct {
	conn *websocket.Conn
}

type binanceSubscription struct {
	fwmarketdata.Subscription
	symbol string
	stream string
	priced bool
}

// binanceControlFrame matches the error/ack frames Binance sends on the
// combined-stream endpoint instead of ticker data; a normal ticker frame has
// no top-level "error", so Error stays nil.
type binanceControlFrame struct {
	ID     int64               `json:"id"`
	Code   *int                `json:"code"`
	Result json.RawMessage     `json:"result"`
	Data   json.RawMessage     `json:"data"`
	Error  *binanceErrorDetail `json:"error"`
}

type binanceErrorDetail struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

func NewBinanceConnector() *binanceConnector {
	return &binanceConnector{
		dial:         dialBinance,
		sleep:        backoff.Sleep,
		fetchSymbols: fetchBinanceSymbols,
		reconnectMin: defaultBinanceReconnectMin,
		reconnectMax: defaultBinanceReconnectMax,
		readTimeout:  defaultBinanceReadTimeout,
	}
}

func dialBinance(ctx context.Context, streamURL string) (binanceConn, error) {
	conn, err := vendorhttp.DialStream(ctx, "binance", streamURL)
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(binanceReadLimit)
	return liveBinanceConn{conn: conn}, nil
}

func (c liveBinanceConn) Read(ctx context.Context) ([]byte, error) {
	_, reader, err := c.conn.Reader(ctx)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(reader)
}

func (c liveBinanceConn) Close(code websocket.StatusCode, reason string) error {
	return c.conn.Close(code, reason)
}

// SetStatusReporter installs the manager's runtime reporter. The manager calls
// it before Subscribe, so the background goroutine reads a stable value.
func (c *binanceConnector) SetStatusReporter(report health.StatusReporter) {
	c.report = report
}

// reportStatus forwards a connection-state transition to the reporter, no-op
// when none is installed.
func (c *binanceConnector) reportStatus(ok bool, errMsg string) {
	if c.report != nil {
		c.report(ok, errMsg)
	}
}

// SetDiagnosticReporter installs the manager's diagnostic reporter. The manager
// calls it before Subscribe, so the background goroutine reads a stable value.
func (c *binanceConnector) SetDiagnosticReporter(report health.DiagnosticReporter) {
	c.diagReport = report
}

// reportDiag forwards a structured diagnostic to the reporter, no-op when none
// is installed.
func (c *binanceConnector) reportDiag(diag health.Diagnostic) {
	if c.diagReport != nil {
		c.diagReport(diag)
	}
}

// Diagnose fetches the Binance exchangeInfo and returns a structured diagnostic
// for each stored subscription whose uppercased symbol is not listed. An empty
// slice means all symbols are valid. Returns an error on HTTP/decode failure so
// the manager can record a self_diagnosis_failed diagnostic.
func (c *binanceConnector) Diagnose(ctx context.Context) ([]health.Diagnostic, error) {
	diagCtx, cancel := context.WithTimeout(ctx, binanceDiagnoseTimeout)
	defer cancel()

	known, err := c.fetchSymbols(diagCtx)
	if err != nil {
		return nil, err
	}

	var findings []health.Diagnostic
	for _, sub := range c.subs {
		if _, ok := known[sub.symbol]; !ok {
			findings = append(findings, binanceUnknownSymbolDiag(sub, known))
		}
	}
	return findings, nil
}

// References returns the Binance API documentation and symbol list URLs.
func (c *binanceConnector) References() (fwmarketdata.ProviderReferences, bool) {
	return fwmarketdata.ProviderReferences{
		DocsURL:    "https://developers.binance.com/docs/binance-spot-api-docs/web-socket-streams",
		SymbolsURL: binanceExchangeInfoURL,
	}, true
}

// VerifySymbol checks external against the Binance symbol catalogue. The
// catalogue is keyed by uppercased symbols (see fetchBinanceSymbols), so a
// trimmed exact-case hit means the operator typed a listed symbol -> Exists.
// Otherwise an uppercased lookup finds a case-folded variant the operator likely
// meant and returns it as a suggestion. A blank external never exists and yields
// no suggestion. An error is returned only when the catalogue fetch fails.
func (c *binanceConnector) VerifySymbol(
	ctx context.Context, external string,
) (fwmarketdata.SymbolVerification, error) {
	verifyCtx, cancel := context.WithTimeout(ctx, binanceDiagnoseTimeout)
	defer cancel()

	known, err := c.fetchSymbols(verifyCtx)
	if err != nil {
		return fwmarketdata.SymbolVerification{}, err
	}

	symbol := strings.TrimSpace(external)
	if symbol == "" {
		return fwmarketdata.SymbolVerification{}, nil
	}
	if _, ok := known[symbol]; ok {
		return fwmarketdata.SymbolVerification{Exists: true}, nil
	}
	// Not present as typed; surface the canonical (uppercased) variant when the
	// catalogue lists it, so the UI can offer "did you mean ETHUSDT?".
	if folded := strings.ToUpper(symbol); folded != symbol {
		if _, ok := known[folded]; ok {
			return fwmarketdata.SymbolVerification{Suggestion: folded}, nil
		}
	}
	return fwmarketdata.SymbolVerification{}, nil
}

func (c *binanceConnector) SearchSymbols(
	ctx context.Context, query fwmarketdata.SymbolSearchQuery,
) ([]fwmarketdata.SymbolMatch, error) {
	searchCtx, cancel := context.WithTimeout(ctx, binanceDiagnoseTimeout)
	defer cancel()

	known, err := c.fetchSymbols(searchCtx)
	if err != nil {
		return nil, err
	}
	return withSymbolAssets(searchSymbolsFromSet(known, query, "SPOT"), known), nil
}

func (c *binanceConnector) Subscribe(
	ctx context.Context, subs []fwmarketdata.Subscription,
) (<-chan fwmarketdata.QuoteUpdate, error) {
	normalized, err := normalizeBinanceSubscriptions(subs)
	if err != nil {
		return nil, err
	}
	c.subs = slices.Clone(normalized)
	for i := range normalized {
		normalized[i].priced = c.retainedSpotPrices[normalized[i].External]
	}
	c.retainedSpotPrices = nil

	runCtx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	c.cancel = cancel
	c.closing = false
	c.mu.Unlock()

	out := make(chan fwmarketdata.QuoteUpdate)
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer close(out)
		c.run(runCtx, normalized, out)
	}()
	return out, nil
}

func (c *binanceConnector) run(
	ctx context.Context, subs []binanceSubscription, out chan<- fwmarketdata.QuoteUpdate,
) {
	// Pre-flight: validate configured symbols once before dialing. This runs in
	// the connector's goroutine, never under any manager lock. reportDiag locks
	// the manager internally and is safe to call from here.
	subs = c.validateSymbols(ctx, subs)
	if len(subs) == 0 {
		c.reportStatus(false, "binance: no valid symbols")
		return
	}

	backoff.RunStream(ctx, c.reconnectMin, c.reconnectMax, c.sleep,
		func() (bool, error) { return c.stream(ctx, subs, out) },
		func(err error) { c.reportStatus(false, "stream error: "+err.Error()) },
	)
}

// validateSymbols fetches the Binance symbol list once (bounded by
// binanceDiagnoseTimeout), partitions subs into valid and dropped, reports each
// dropped symbol via diagReport, and returns only the valid subset. On fetch
// error it warns and returns all subs unchanged (graceful degradation).
// Called from the connector's goroutine; never under any manager lock.
func (c *binanceConnector) validateSymbols(
	ctx context.Context, subs []binanceSubscription,
) []binanceSubscription {
	// No symbol fetcher configured: pre-flight validation is unavailable, so
	// proceed with the subs unchanged (same graceful degradation as a fetch
	// error below).
	if c.fetchSymbols == nil {
		return subs
	}
	validateCtx, cancel := context.WithTimeout(ctx, binanceDiagnoseTimeout)
	defer cancel()

	known, err := c.fetchSymbols(validateCtx)
	if err != nil {
		c.reportDiag(health.Diagnostic{
			Level:       health.DiagWarn,
			Code:        health.CodeSelfDiagnosisFailed,
			Kind:        health.DiagKindProvider,
			Title:       "Self-diagnosis failed",
			Detail:      "symbol validation unavailable: " + err.Error(),
			Remediation: "Couldn't validate against the provider; try Restart feeds.",
			Actions:     []health.DiagnosticAction{{Type: health.ActionRestart}, {Type: health.ActionOpenDocs}},
		})
		return subs
	}

	// Keep c.subs intact for Diagnose: it may run concurrently later and must see
	// every configured symbol, including the ones this runtime pass drops.
	valid := make([]binanceSubscription, 0, len(subs))
	for _, sub := range subs {
		if _, ok := known[sub.symbol]; ok {
			valid = append(valid, sub)
		} else {
			c.reportDiag(binanceUnknownSymbolDiag(sub, known))
		}
	}
	return valid
}

// binanceUnknownSymbolDiag builds a structured unknown-symbol diagnostic for a
// subscription that is not listed on Binance, with close external candidates.
func binanceUnknownSymbolDiag(
	sub binanceSubscription, known map[string]symbolAssets,
) health.Diagnostic {
	remediation := "Remove this instrument and add one with a valid Binance symbol" +
		" (e.g. ETHUSDT). See the valid symbols list."
	suggestions := symbolPrefixSuggestionsFromSet(known, sub.External)
	if len(suggestions) > 0 {
		remediation += " Did you mean: " + strings.Join(suggestions, ", ") + "?"
	}
	return health.Diagnostic{
		Level:       health.DiagError,
		Code:        health.CodeUnknownSymbol,
		Kind:        health.DiagKindConfig,
		Instrument:  sub.External,
		Title:       fmt.Sprintf("Symbol %q not found on Binance", sub.External),
		Detail:      fmt.Sprintf("The configured external symbol %q is not a Binance trading symbol.", sub.External),
		Remediation: remediation,
		Actions: []health.DiagnosticAction{
			{Type: health.ActionRemoveInstrument, Target: sub.External},
			{Type: health.ActionOpenSymbols},
		},
	}
}

// stream dials, reads messages, and forwards parsed quotes to out. It returns
// true when at least one quote was parsed; run uses it to reset the backoff.
func (c *binanceConnector) stream(
	ctx context.Context, subs []binanceSubscription, out chan<- fwmarketdata.QuoteUpdate,
) (bool, error) {
	conn, err := c.dial(ctx, binanceStreamURL(subs))
	if err != nil {
		return false, err
	}
	select {
	case <-ctx.Done():
		closeStream("binance", conn)
		return false, ctx.Err()
	default:
	}
	c.setActiveConn(conn)
	// Connected (or recovered after a prior failure): clear any error state.
	c.reportStatus(true, "")
	defer func() {
		closeStream("binance", conn)
		c.clearActiveConn()
	}()

	// One-shot "receiving data but cannot parse it" diagnostic. We emit it at
	// most once per stream call: after unparsableThreshold frames arrive with
	// zero successfully parsed, we fire the diagnostic and stop counting.
	const unparsableThreshold = 3
	var unparsableSeen, framesParsed int
	unparsableReported := false

	for {
		payload, err := readStreamFrame(ctx, c.readTimeout, conn.Read)
		if err != nil {
			return framesParsed > 0, err
		}

		// A persistent config problem (e.g. invalid symbol) keeps the WS open
		// but replaces ticker data with an error frame; surface it and keep
		// the connection so valid streams still deliver. Benign acks
		// ({"result":null,...}) have no "error" object and fall through.
		var frame binanceControlFrame
		if err := json.Unmarshal(payload, &frame); err == nil &&
			frame.Error != nil && frame.Error.Msg != "" {
			c.reportStatus(false, "binance: "+frame.Error.Msg)
			continue
		}

		update, sub := parseBinanceQuoteUpdate(payload, subs)
		if sub == nil {
			if !unparsableReported {
				unparsableSeen++
				if unparsableSeen >= unparsableThreshold && framesParsed == 0 {
					unparsableReported = true
					c.reportDiag(health.Diagnostic{
						Level:       health.DiagError,
						Code:        health.CodeUnparsableData,
						Kind:        health.DiagKindProvider,
						Title:       "Receiving data but cannot parse it",
						Detail:      "The source is sending data but Officer could not decode it (likely a format mismatch).",
						Remediation: "This is an internal issue, not your configuration - please report it.",
						Actions:     []health.DiagnosticAction{{Type: health.ActionRestart}},
					})
				}
			}
			continue
		}

		if !publishSpotQuote(&sub.priced, update) {
			continue
		}
		framesParsed++
		select {
		case <-ctx.Done():
			return framesParsed > 0, ctx.Err()
		case out <- update:
		}
	}
}

func (c *binanceConnector) Close() {
	c.mu.Lock()
	c.closing = true
	cancel := c.cancel
	active := c.active
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if active != nil {
		closeStream("binance", active)
	}
	c.wg.Wait()
}

func (c *binanceConnector) setActiveConn(conn binanceConn) {
	c.mu.Lock()
	closing := c.closing
	if !closing {
		c.active = conn
	}
	c.mu.Unlock()
	if closing {
		closeStream("binance", conn)
	}
}

func (c *binanceConnector) clearActiveConn() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active = nil
}

// fetchBinanceSymbols fetches the Binance exchange info and returns its
// uppercased symbols with their base and quote assets. It is the default
// implementation of fetchSymbols.
func fetchBinanceSymbols(ctx context.Context) (map[string]symbolAssets, error) {
	info, err := binance.FetchExchangeInfo(ctx, http.DefaultClient, binance.DataURL)
	if err != nil {
		return nil, err
	}
	set := make(map[string]symbolAssets, len(info.Symbols))
	for _, s := range info.Symbols {
		set[strings.ToUpper(s.Symbol)] = newSymbolAssets(s.BaseAsset, s.QuoteAsset)
	}
	return set, nil
}

func normalizeBinanceSubscriptions(
	subs []fwmarketdata.Subscription,
) ([]binanceSubscription, error) {
	normalized := make([]binanceSubscription, 0, len(subs))
	for _, sub := range subs {
		symbol := strings.TrimSpace(sub.External)
		if symbol == "" {
			return nil, missingExternalSymbolError("binance", sub)
		}
		symbol = strings.ToUpper(symbol)
		if symbol == "" {
			return nil, invalidExternalSymbolError("binance", sub.External)
		}
		normalized = append(normalized, binanceSubscription{
			Subscription: sub,
			symbol:       symbol,
			stream:       strings.ToLower(symbol) + "@ticker",
		})
	}
	return normalized, nil
}

// binanceStreamURL builds the combined-stream URL. The streams query value must
// contain literal "@" and "/" separators; percent-encoding (%40, %2F) causes
// Binance to treat the whole value as one unknown stream and send no data.
func binanceStreamURL(subs []binanceSubscription) string {
	streams := make([]string, 0, len(subs))
	for _, sub := range subs {
		streams = append(streams, sub.stream)
	}
	slices.Sort(streams)
	return binanceStreamBaseURL + "?streams=" + strings.Join(streams, "/")
}

// rawString unmarshals a json.RawMessage as a Go string. Returns "" on any
// error (missing key, null, wrong type); callers treat empty as zero.
func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

// rawInt64 unmarshals a json.RawMessage as an int64. Returns 0 on any error.
func rawInt64(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0
	}
	return n
}

// rawBool unmarshals a json.RawMessage as a bool and reports whether decoding
// succeeded.
func rawBool(raw json.RawMessage) (bool, bool) {
	if len(raw) == 0 {
		return false, false
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, false
	}
	return value, true
}

func parseBinanceQuoteUpdate(
	payload []byte, subs []binanceSubscription,
) (fwmarketdata.QuoteUpdate, *binanceSubscription) {
	// Decode the envelope; Data stays as raw JSON so we can re-decode it by
	// exact key below, bypassing Go's case-insensitive struct matching.
	var message binanceControlFrame
	if err := json.Unmarshal(payload, &message); err != nil {
		return fwmarketdata.QuoteUpdate{}, nil
	}

	symbol, q, ok := binanceTicker(message.Data)
	if ok {
		var first *binanceSubscription
		for i := range subs {
			sub := &subs[i]
			if sub.symbol != symbol {
				continue
			}
			if first == nil {
				first = sub
			}
			if hasSpotPrice(q) || (sub.priced && sub.Base == first.Base && sub.Quote == first.Quote) {
				return sub.BindQuote(q), sub
			}
		}
		if first != nil {
			return first.BindQuote(q), first
		}
	}
	return fwmarketdata.QuoteUpdate{}, nil
}

func binanceTicker(data json.RawMessage) (string, fwmarketdata.QuoteUpdate, bool) {
	// Exact keys keep close time C separate from last price c.
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return "", fwmarketdata.QuoteUpdate{}, false
	}
	symbol := strings.ToUpper(strings.TrimSpace(rawString(fields["s"])))
	stamp := rawInt64(fields["E"])
	mark, mOK := spotPrice(fields["c"], fields["n"])
	bid, bOK := spotPrice(fields["b"], fields["B"])
	ask, aOK := spotPrice(fields["a"], fields["A"])
	q := fwmarketdata.QuoteUpdate{AsOf: time.UnixMilli(stamp).UTC(), Mark: mark, Bid: bid, Ask: ask}
	return symbol, q, mOK && bOK && aOK && symbol != "" && stamp > 0
}
