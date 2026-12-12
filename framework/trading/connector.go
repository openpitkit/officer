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
	"errors"
	"time"

	"go.openpit.dev/officer/framework/domain"
)

// ErrRejected means the venue refused, or would refuse, the order. No venue
// order exists, including when a pre-check returns this error.
var ErrRejected = errors.New("trading: venue rejected the order")

// ErrUnsupported means the connector cannot trade this order or instrument.
var ErrUnsupported = errors.New("trading: not supported by the connector")

// ErrOrderGone confirms the venue has irretrievably lost the order and cannot
// produce more fills. Reconciliation cancels the remaining Officer reservation.
var ErrOrderGone = errors.New("trading: venue order is irretrievably gone")

// TestExecutionRefusal is the final policy or quote refusal of an Execution order.
// RuleIndexes identifies the matching rules; no match is an empty array.
type TestExecutionRefusal struct {
	Code        string `json:"code"`
	BaseAsset   string `json:"baseAsset"`
	QuoteAsset  string `json:"quoteAsset"`
	RuleIndexes []int  `json:"ruleIndexes"`
	Message     string `json:"message"`
}

func (r *TestExecutionRefusal) Error() string { return r.Message }
func (r *TestExecutionRefusal) Unwrap() error { return ErrRejected }

// ErrNotSent means this Send call made no connector send call and left no
// venue link of its own. The order was not sent by this call. A caller that
// held the order for this one send may treat it as not sent; an existing link
// from another send makes cancellation refuse.
var ErrNotSent = errors.New("order was not handed to the venue")

// ErrAdjustmentRejected means the core rejected a venue fee adjustment. The
// adjustment id has been consumed; the wrapped error must include the reason.
var ErrAdjustmentRejected = errors.New("trading: adjustment rejected")

// Order carries the mapped venue instrument and exact Officer order amount.
type Order struct {
	ClientOrderID string // Runtime-generated; unique per connection.
	Symbol        string // Venue symbol from the instrument mapping.
	BaseAsset     string // Officer base asset of the instrument mapping.
	QuoteAsset    string // Officer quote asset of the instrument mapping.
	Side          domain.OrderSide
	AmountKind    domain.OrderAmountKind
	Quantity      string // Exact decimal Officer order amount.
	LimitPrice    string // Exact decimal; empty for a market order.
	VenueAccount  string // Empty when the venue has no account selection.
	Route         string // Connector-read per-order JSON.
}

// Ack is the venue's acknowledgement of a successful send.
type Ack struct{ VenueOrderID string }

// OrderRef identifies an order even before its venue id is known.
type OrderRef struct {
	ClientOrderID string
	VenueOrderID  string
	// Symbol is the venue symbol of the order's instrument mapping on this
	// connection at lookup time; empty when its base/quote has no mapping.
	// If Lookup needs a symbol, it must return an error for an empty Symbol,
	// never found=false: reconciliation would mark the Officer order cancelled
	// and release its reservation while the venue order may still be live.
	Symbol string
	// Side is the side of Officer's order on Lookup; empty in stream events.
	Side domain.OrderSide
	// CreatedAt is when Officer created the venue link, before sending the
	// order, by Officer's own clock as stored by the runtime; zero in stream
	// events. It is not a venue timestamp: a Lookup that bounds a venue-side
	// search window with it must widen the window by its own clock-skew
	// margin. If Lookup needs this time to prove absence, it must return an
	// error for a zero CreatedAt, never found=false: reconciliation would
	// mark the Officer order cancelled and release its reservation while the
	// venue order may still be live.
	CreatedAt time.Time
}

// CommissionLeg identifies the order's venue leg used to pay a commission.
type CommissionLeg string

const (
	CommissionLegBase  CommissionLeg = "base"
	CommissionLegQuote CommissionLeg = "quote"
)

// Fill is one execution, preserving venue quantities and commission currency.
type Fill struct {
	// VenueTradeID is the venue's identifier of this execution, set by connectors
	// that record it; empty otherwise. Identified histories must include every
	// booked ID with its original quantity and price, with no duplicate IDs.
	VenueTradeID   string
	Quantity       string // This execution's exact decimal quantity.
	Price          string // This execution's exact decimal price.
	CumQuantity    string // Cumulative filled quantity after this execution.
	LeavesQuantity string // Venue open quantity; non-negative plain decimal.
	Final          bool   // The venue reports fully filled with this execution.
	Commission     *domain.Commission
	At             time.Time

	// CommissionLeg is set when commission is paid in the order's venue base
	// or quote asset; empty means Commission.Currency is the asset to book.
	// When set, Commission.Currency must be the venue's non-empty asset code
	// as reported; the runtime books it in the order's Officer base or quote
	// asset instead.
	CommissionLeg CommissionLeg
}

// VenueStatus is the venue's current lifecycle state.
type VenueStatus string

const (
	VenueStatusOpen   VenueStatus = "open"
	VenueStatusFilled VenueStatus = "filled"
	// VenueStatusCancelled includes venue cancellation, expiry and rejection.
	VenueStatusCancelled VenueStatus = "cancelled"
	// VenueStatusReplaced requires operator attention; replacements are not
	// followed.
	VenueStatusReplaced VenueStatus = "replaced"
)

// Snapshot contains every execution so far, in execution order. Reconciliation
// appends unseen VenueTradeIDs even when equal-time executions change order.
// Histories without trade IDs are reconciled by cumulative quantity.
type Snapshot struct {
	VenueOrderID   string
	Status         VenueStatus
	FilledQuantity string // Venue cumulative filled quantity.
	Fills          []Fill
	Reason         string // Venue terminal text, intended for logs.
}

// EventKind identifies a stream message the runtime must process.
type EventKind string

const (
	// EventConnected requests reconciliation after every stream (re)connect.
	EventConnected EventKind = "connected"
	// EventFill carries one execution in Fill.
	EventFill EventKind = "fill"
	// EventOrder requests Lookup for another order change, including terminals.
	EventOrder EventKind = "order"
)

// Event identifies a venue order by client id. EventOrder data is read through
// Lookup, so a terminal stream message cannot bypass missing fills.
// Every event about an Officer order must carry its Officer ClientOrderID in
// Ref, even when the venue order id is also known.
type Event struct {
	Kind EventKind
	Ref  OrderRef
	Fill Fill
}

// Connector places and tracks orders on one trading connection. The connector
// owns credentials; its errors and venue text must never contain credentials.
// Every event about an Officer order must carry the ClientOrderID supplied to
// Send. The runtime keys venue orders by that id, not by the venue order id.
//
// A connector may implement health.StatusReporting and
// health.DiagnosticReporting; the runtime wires both before Subscribe. A
// failed stream (re)connect reports ok=false, and a confirmed (re)connect
// reports ok=true. A failure report carries a short, non-empty,
// credential-free message.
type Connector interface {
	// Subscribe starts a self-reconnecting stream. Every (re)connect emits
	// EventConnected; cancellation or Close ends and closes the channel.
	Subscribe(ctx context.Context) (<-chan Event, error)
	// Send acknowledges with a non-empty venue id. ErrRejected and
	// ErrUnsupported are definitive: no order exists. Other errors leave the
	// outcome unknown and must not cause another send.
	Send(ctx context.Context, order Order) (Ack, error)
	// Lookup returns found=false when the venue does not know the client id.
	Lookup(ctx context.Context, ref OrderRef) (Snapshot, bool, error)
	Close()
}

// PreChecker checks venue rules before Officer takes a reservation. A venue
// refusal wraps ErrRejected or ErrUnsupported.
type PreChecker interface {
	PreCheck(ctx context.Context, order Order) error
}

// AccountInfo is the venue-side account a connection's credentials reach.
type AccountInfo struct {
	// Identity is the stable venue account identity, such as Alpaca's
	// account id.
	Identity string
	Status   string
}

// AccountChecker identifies the account reached without opening a stream.
type AccountChecker interface {
	CheckAccount(ctx context.Context) (AccountInfo, error)
}

// SymbolMatch describes a venue symbol offered for instrument mapping.
// BaseAsset and QuoteAsset are the venue's own base and quote asset codes of a
// currency pair, set together and only when the venue's catalogue states them.
type SymbolMatch struct {
	Symbol, Name, Class, Exchange string
	BaseAsset, QuoteAsset         string
	Tradable                      bool
}

// SymbolSearcher searches venue symbols without opening a stream. An empty
// trimmed query returns an empty, non-nil slice without contacting the venue.
// No matches returns an empty slice; only venue or transport failures return
// an error.
type SymbolSearcher interface {
	SearchSymbols(ctx context.Context, query string) ([]SymbolMatch, error)
}

// SymbolVerifier checks a mapped venue symbol without opening a stream.
type SymbolVerifier interface {
	VerifySymbol(ctx context.Context, external string) (SymbolVerification, error)
}

// SymbolVerification reports whether the venue knows and can trade a symbol.
type SymbolVerification struct {
	Exists   bool
	Tradable bool
	Details  string
}

// FeeReader is implemented by a venue that posts fees separately from fills.
// Its errors and fee text must never contain credentials.
type FeeReader interface {
	// Fees returns one venue page, oldest first, strictly after the activity
	// id after. Empty after starts at since. Next is the last activity id to
	// continue from, or empty for the last page. Fees preceding a read error
	// may be returned and consumed before retrying after their last id.
	// Reads and asset discovery must honor context cancellation.
	Fees(ctx context.Context, since time.Time, after string) (fees []Fee, next string, err error)
	// InstrumentAssets returns the venue's base and quote asset codes for a
	// venue symbol, without network access.
	InstrumentAssets(symbol string) (base, quote string, err error)
}

// FeeStatus determines whether a posted fee can be applied as an adjustment.
type FeeStatus string

const (
	// FeeExecuted is a posted fee to apply.
	FeeExecuted FeeStatus = "executed"
	// FeeNotApplicable is never applied; Detail explains the venue shape or
	// status requiring operator attention.
	FeeNotApplicable FeeStatus = "not_applicable"
)

// Fee is a separate venue activity, never a computed execution commission.
type Fee struct {
	ID     string    // Venue fee id, unique per connection.
	Asset  string    // Venue asset code charged, set for FeeExecuted.
	Amount string    // Signed exact decimal balance delta; negative is a charge.
	Status FeeStatus // Whether to apply the activity.
	Detail string    // Venue text or reason it is not applicable.
	At     time.Time // Activity creation time.
}
