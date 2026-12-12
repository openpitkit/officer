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

package domain_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/openpit/param"
)

func TestBalanceJSONPreservesCurrencyAndExactAmounts(t *testing.T) {
	t.Parallel()
	want := domain.Balance{
		Account: "desk", Asset: "BTC", AccountCurrency: "EUR",
		RealizedPnl: "-0.00000000000000000000000001", AverageEntryPrice: "9007199254740993.99",
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got domain.Balance
	if err := json.Unmarshal(data, &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("balance round trip: %+v, %v", got, err)
	}
}

func TestExecutionReportRequestFromInputOmitsInternalSettlementContext(t *testing.T) {
	t.Parallel()

	request := domain.ExecutionReportRequestFromInput(domain.ExecutionReportInput{
		LockPrice: "100.25",
		Lock:      []byte{0x00, 0x7f, 0xff},
	})
	encoded, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if bytes.Contains(encoded, []byte(`"lock":`)) {
		t.Fatalf("execution-report audit snapshot exposed opaque lock: %s", encoded)
	}
	if !bytes.Contains(encoded, []byte(`"lockPrice":"100.25"`)) {
		t.Fatalf("execution-report audit snapshot lost display price: %s", encoded)
	}
}

// TestCallerTightenOnly pins that an agent over MCP is the only caller that may
// only tighten risk state.
func TestCallerTightenOnly(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		source domain.Source
		want   bool
	}{
		{domain.SourceMCP, true},
		{domain.SourcePanel, false},
		{domain.SourceAPI, false},
		{domain.SourceSystem, false},
		{"", false},
	} {
		caller := domain.Caller{
			Source: tc.source, Principal: domain.PrincipalOperator,
		}
		if got := caller.TightenOnly(); got != tc.want {
			t.Errorf(
				"Caller{Source: %q}.TightenOnly() = %v, want %v",
				tc.source, got, tc.want,
			)
		}
	}
}

// --- ValidateAccountID ---

func TestValidateAccountID(t *testing.T) {
	t.Parallel()

	// multibyte: 64 Cyrillic code points = 128 bytes - must be accepted.
	cyrillic64 := strings.Repeat("я", 64)
	if utf8.RuneCountInString(cyrillic64) != 64 {
		t.Fatal("test setup: expected 64 code points")
	}
	// 65 Cyrillic code points = 130 bytes - must be rejected.
	cyrillic65 := strings.Repeat("я", 65)

	ok := []struct {
		name string
		id   string
	}{
		{"simple", "acc-1"},
		{"single char", "a"},
		{"max length", strings.Repeat("x", 64)},
		{"numbers", "1234567890"},
		{"symbols", "acc_1.2/3"},
		{"multibyte 64 code points", cyrillic64},
	}
	for _, tc := range ok {
		t.Run("ok/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := domain.ValidateAccountID(domain.AccountID(tc.id)); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	bad := []struct {
		name string
		id   string
	}{
		{"empty", ""},
		{"over 64", strings.Repeat("x", 65)},
		{"multibyte 65 code points", cyrillic65},
		{"leading space", " acc"},
		{"trailing space", "acc "},
		{"non-printable", "acc\x01"},
		{"invalid UTF-8", "acc\xff"},
		// A dot segment survives encodeURIComponent and is then resolved away by
		// the URL parser, so the account would be unreachable at its own path.
		{"dot", "."},
		{"dot dot", ".."},
	}
	for _, tc := range bad {
		t.Run("err/"+tc.name, func(t *testing.T) {
			t.Parallel()
			err := domain.ValidateAccountID(domain.AccountID(tc.id))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
		})
	}
}

func TestValidatePrincipalID(t *testing.T) {
	t.Parallel()

	for _, id := range []string{
		"operator",
		strings.Repeat("x", 64),
		strings.Repeat("я", 64),
	} {
		if err := domain.ValidatePrincipalID(id); err != nil {
			t.Errorf("ValidatePrincipalID(%q): %v", id, err)
		}
	}

	for _, id := range []string{
		"",
		strings.Repeat("x", 65),
		" operator",
		"operator ",
		"operator\x00",
		"operator\xff",
	} {
		err := domain.ValidatePrincipalID(id)
		if !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("ValidatePrincipalID(%q) = %v, want ErrInvalid", id, err)
		}
	}
}

func TestValidatePnlHaltReason(t *testing.T) {
	t.Parallel()

	ok := []struct {
		name   string
		reason domain.PnlHaltReason
	}{
		{"empty", ""},
		{"missing fx", domain.PnlHaltReasonMissingFx},
		{"missing account currency", domain.PnlHaltReasonMissingAccountCurrency},
		{"missing initial pnl", domain.PnlHaltReasonMissingInitialPnl},
		{"missing cost basis", domain.PnlHaltReasonMissingCostBasis},
		{"arithmetic overflow", domain.PnlHaltReasonArithmeticOverflow},
	}
	for _, tc := range ok {
		t.Run("ok/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := domain.ValidatePnlHaltReason(tc.reason); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	bad := []struct {
		name   string
		reason domain.PnlHaltReason
	}{
		{"typo", "missing_fxx"},
		{"unmappable", "unknown"},
		{"whitespace", " "},
		{"padded known reason", " missing_fx"},
		{"wrong case", "MISSING_FX"},
		{"arbitrary text", "engine broke"},
	}
	for _, tc := range bad {
		t.Run("err/"+tc.name, func(t *testing.T) {
			t.Parallel()
			err := domain.ValidatePnlHaltReason(tc.reason)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
		})
	}
}

func TestValidateAdjustmentType(t *testing.T) {
	t.Parallel()

	for _, typ := range []domain.AdjustmentType{
		domain.AdjustmentTypeVenueFee,
		domain.AdjustmentTypeDeposit,
		domain.AdjustmentTypeWithdrawal,
		domain.AdjustmentTypeCorrection,
	} {
		if err := domain.ValidateAdjustmentType(typ); err != nil {
			t.Errorf("ValidateAdjustmentType(%q): %v", typ, err)
		}
	}

	bad := []struct {
		name       string
		typ        domain.AdjustmentType
		constraint string
		want       string
	}{
		{"empty", "", "required", "type is required"},
		{"unknown", "rebate", "unsupported_value", `type "rebate" must be one of`},
		{"wrong case", "DEPOSIT", "unsupported_value", `type "DEPOSIT" must be one of`},
	}
	for _, tc := range bad {
		t.Run("err/"+tc.name, func(t *testing.T) {
			t.Parallel()
			err := domain.ValidateAdjustmentType(tc.typ)
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
			if got := domain.ValidationPointer(err); got != "/type" {
				t.Fatalf("ValidationPointer = %q, want %q", got, "/type")
			}
			if got := domain.ValidationConstraint(err); got != tc.constraint {
				t.Fatalf("ValidationConstraint = %q, want %q", got, tc.constraint)
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.want) {
				t.Fatalf("error %q does not contain %q", msg, tc.want)
			}
			if !strings.Contains(msg, `"venue_fee", "deposit", "withdrawal" or "correction"`) {
				t.Fatalf("error %q does not list the allowed values", msg)
			}
		})
	}
}

// TestValidateSettingWriteKey pins which keys the generic realm-setting writer
// refuses: an empty key, and each key reserved for its owner's dedicated path,
// named in the refusal. Every other key stays writable.
func TestValidateSettingWriteKey(t *testing.T) {
	t.Parallel()

	for _, key := range []string{"example_key", "spot_funds", "no_esign_extra"} {
		if err := domain.ValidateSettingWriteKey(key); err != nil {
			t.Errorf("ValidateSettingWriteKey(%q) = %v, want nil", key, err)
		}
	}

	for _, tc := range []struct {
		key        string
		constraint string
		want       string
	}{
		{"", "required", "setting key is empty"},
		{domain.SettingKeyNoESign, "reserved", "the signing configuration"},
		// The wire key itself, so a renamed constant cannot slip past.
		{"spot_funds_limit_mode", "reserved", "the Spot Funds limit-mode configuration"},
	} {
		t.Run("err/"+tc.key, func(t *testing.T) {
			t.Parallel()
			err := domain.ValidateSettingWriteKey(tc.key)
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("ValidateSettingWriteKey(%q) = %v, want ErrInvalid", tc.key, err)
			}
			if got := domain.ValidationPointer(err); got != "/key" {
				t.Fatalf("ValidationPointer = %q, want %q", got, "/key")
			}
			if got := domain.ValidationConstraint(err); got != tc.constraint {
				t.Fatalf("ValidationConstraint = %q, want %q", got, tc.constraint)
			}
			if msg := err.Error(); !strings.Contains(msg, tc.want) {
				t.Fatalf("error %q does not contain %q", msg, tc.want)
			}
		})
	}
}

func TestValidateTitle(t *testing.T) {
	t.Parallel()

	// multibyte: 256 CJK code points = 768 bytes - must be accepted.
	cjk256 := strings.Repeat("字", 256)
	if utf8.RuneCountInString(cjk256) != 256 {
		t.Fatal("test setup: expected 256 code points")
	}
	// 257 CJK code points = 771 bytes - must be rejected.
	cjk257 := strings.Repeat("字", 257)

	ok := []struct {
		name  string
		title string
	}{
		{"empty", ""},
		{"display", "Desk Alpha"},
		{"max length ascii", strings.Repeat("x", 256)},
		{"multibyte 256 code points", cjk256},
	}
	for _, tc := range ok {
		t.Run("ok/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := domain.ValidateTitle(tc.title); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	bad := []struct {
		name  string
		title string
	}{
		{"over 256 ascii", strings.Repeat("x", 257)},
		{"multibyte 257 code points", cjk257},
		{"non-printable", "Desk\x01Alpha"},
		{"invalid UTF-8", "Desk\xffAlpha"},
	}
	for _, tc := range bad {
		t.Run("err/"+tc.name, func(t *testing.T) {
			t.Parallel()
			err := domain.ValidateTitle(tc.title)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
		})
	}
}

// --- ValidateNotes ---

func TestValidateNotes(t *testing.T) {
	t.Parallel()

	// multibyte: 4096 Cyrillic code points = 8192 bytes - must be accepted.
	cyrillic4096 := strings.Repeat("я", 4096)
	if utf8.RuneCountInString(cyrillic4096) != 4096 {
		t.Fatal("test setup: expected 4096 code points")
	}
	// 4097 code points - must be rejected.
	cyrillic4097 := strings.Repeat("я", 4097)

	ok := []struct {
		name  string
		notes string
	}{
		{"empty", ""},
		{"ascii max", strings.Repeat("x", 4096)},
		{"multibyte 4096 code points", cyrillic4096},
	}
	for _, tc := range ok {
		t.Run("ok/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := domain.ValidateNotes(tc.notes); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	bad := []struct {
		name  string
		notes string
	}{
		{"over 4096 ascii", strings.Repeat("x", 4097)},
		{"multibyte 4097 code points", cyrillic4097},
		{"invalid UTF-8", "note\xff"},
	}
	for _, tc := range bad {
		t.Run("err/"+tc.name, func(t *testing.T) {
			t.Parallel()
			err := domain.ValidateNotes(tc.notes)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
		})
	}
}

// --- ValidateGroupID ---

func TestValidateGroupID(t *testing.T) {
	t.Parallel()

	// multibyte: 64 Cyrillic code points = 128 bytes - must be accepted.
	cyrillic64 := strings.Repeat("я", 64)
	if utf8.RuneCountInString(cyrillic64) != 64 {
		t.Fatal("test setup: expected 64 code points")
	}
	// 65 Cyrillic code points - must be rejected.
	cyrillic65 := strings.Repeat("я", 65)

	ok := []struct {
		name string
		id   string
	}{
		{"simple", "grp-1"},
		{"max length ascii", strings.Repeat("x", 64)},
		{"multibyte 64 code points", cyrillic64},
		// Only the bare sentinel is reserved; a hyphen anywhere else is ordinary.
		{"leading hyphen", "-grp"},
		{"double hyphen", "--"},
	}
	for _, tc := range ok {
		t.Run("ok/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := domain.ValidateGroupID(tc.id); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	bad := []struct {
		name string
		id   string
	}{
		{"empty", ""},
		{"over 64 ascii", strings.Repeat("x", 65)},
		{"multibyte 65 code points", cyrillic65},
		{"leading space", " grp"},
		{"trailing space", "grp "},
		{"non-printable", "grp\x01"},
		{"invalid UTF-8", "grp\xff"},
		{"dot", "."},
		{"dot dot", ".."},
		// The default-group path sentinel: a real group named "-" would be
		// shadowed by /groups/-/... and could never be renamed or deleted.
		{"reserved sentinel", "-"},
	}
	for _, tc := range bad {
		t.Run("err/"+tc.name, func(t *testing.T) {
			t.Parallel()
			err := domain.ValidateGroupID(tc.id)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
		})
	}
}

// TestValidateAssetClassID_PathDotSegments pins the third dictionary code on
// the same rule: a dot segment is resolved away by the URL parser, so the class
// could never be addressed at /asset-classes/{code}.
func TestValidateAssetClassID_PathDotSegments(t *testing.T) {
	t.Parallel()

	if err := domain.ValidateAssetClassID("equity.fx"); err != nil {
		t.Fatalf("an interior dot must stay legal: %v", err)
	}
	for _, id := range []string{".", ".."} {
		if err := domain.ValidateAssetClassID(id); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("ValidateAssetClassID(%q) = %v, want ErrInvalid", id, err)
		}
	}
}

// TestValidateAsset_Printable covers the asset code specifically: it is the one
// dictionary string that crosses the FFI as a string view, so a control
// character must not pass the boundary. The existing whitespace rule already
// rejects "\n" and "\t", so the gap is the non-space control characters.
func TestValidateAsset_Printable(t *testing.T) {
	t.Parallel()

	if err := domain.ValidateAsset("USD"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	bad := []struct {
		name  string
		asset string
	}{
		{"nul", "US\x00D"},
		{"bell", "USD\x07"},
		{"delete", "USD\x7f"},
		{"invalid UTF-8", "US\xffD"},
		// U+202E written as a rune constant: a literal right-to-left override in
		// the source would reorder this file for a human reader.
		{"bidi override", "US" + string(rune(0x202e)) + "D"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := domain.ValidateAsset(tc.asset); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("ValidateAsset(%q) = %v, want ErrInvalid", tc.asset, err)
			}
		})
	}
}

// TestValidateAsset_PathDotSegments pins the asset code on the same rule as the
// sibling dictionaries: a dot segment is resolved away by the URL parser, so the
// asset could never be addressed at /assets/{code}.
func TestValidateAsset_PathDotSegments(t *testing.T) {
	t.Parallel()

	if err := domain.ValidateAsset("BRK.A"); err != nil {
		t.Fatalf("an interior dot must stay legal: %v", err)
	}
	for _, asset := range []string{".", ".."} {
		if err := domain.ValidateAsset(asset); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("ValidateAsset(%q) = %v, want ErrInvalid", asset, err)
		}
	}
}

// TestValidateBlockReason covers the operator-supplied reason: free text is
// allowed, but a newline is not - the reason is rendered verbatim into the
// audit detail line, where it could otherwise forge a second record.
func TestValidateBlockReason(t *testing.T) {
	t.Parallel()

	ok := []struct {
		name   string
		reason string
	}{
		{"empty", ""},
		{"free text", "margin breach: desk 4, 09:15"},
		{"multibyte", "превышен лимит"},
		{"max length", strings.Repeat("x", 4096)},
	}
	for _, tc := range ok {
		t.Run("ok/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := domain.ValidateBlockReason(tc.reason); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	bad := []struct {
		name   string
		reason string
	}{
		{"over 4096", strings.Repeat("x", 4097)},
		{"newline", "risk\nblock account acc-2: forged"},
		{"carriage return", "risk\rforged"},
		{"nul", "risk\x00"},
		{"invalid UTF-8", "risk\xff"},
	}
	for _, tc := range bad {
		t.Run("err/"+tc.name, func(t *testing.T) {
			t.Parallel()
			err := domain.ValidateBlockReason(tc.reason)
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("ValidateBlockReason(%q) = %v, want ErrInvalid", tc.reason, err)
			}
		})
	}
}

// TestNormalizeReason covers the write-side normalizer for machine-produced
// reasons: non-printable runes are dropped and legal text is returned unchanged.
// U+200B is the interesting case - it is format-class, not control-class, so the
// engine-boundary scrub keeps it while ValidateReason rejects it.
func TestNormalizeReason(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		reason string
		want   string
	}{
		{"empty", "", ""},
		{"clean text", "margin breach: desk 4, 09:15", "margin breach: desk 4, 09:15"},
		{"multibyte", "превышен лимит", "превышен лимит"},
		// Written as an escape: a literal U+200B is invisible in this source.
		{"zero width space", "kill\u200bswitch", "killswitch"},
		{"newline", "risk\nblock account acc-2: forged", "riskblock account acc-2: forged"},
		{"nul", "risk\x00", "risk"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := domain.NormalizeReason(tc.reason); got != tc.want {
				t.Fatalf("NormalizeReason(%q) = %q, want %q", tc.reason, got, tc.want)
			}
		})
	}
}

// TestNormalizeReason_TruncatesByCodePoints pins the length bound at code
// points, not bytes: a multibyte reason must be cut on a rune boundary, or the
// persisted value would be invalid UTF-8 that no restore could accept.
func TestNormalizeReason_TruncatesByCodePoints(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, unit string }{
		{"ascii", "x"},
		{"multibyte", "ю"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := domain.NormalizeReason(strings.Repeat(tc.unit, 5000))
			if !utf8.ValidString(got) {
				t.Fatal("truncation split a rune")
			}
			if n := utf8.RuneCountInString(got); n != 4096 {
				t.Fatalf("code points = %d, want 4096", n)
			}
			if want := strings.Repeat(tc.unit, 4096); got != want {
				t.Fatal("truncation changed the retained prefix")
			}
		})
	}
}

// TestNormalizeReason_OutputPassesValidator is the property the engine-mirror
// write seam relies on: whatever the engine composes, the persisted form is one
// the restore path accepts, so the rollback archive stays restorable.
func TestNormalizeReason_OutputPassesValidator(t *testing.T) {
	t.Parallel()

	reasons := []string{
		"",
		"margin breach: desk 4",
		"kill\u200bswitch [code=pnl_bound_breached]",
		"risk\nforged",
		strings.Repeat("x", 5000),
		// Multibyte at the length boundary, both plain and interleaved with a
		// non-printable rune so truncation lands mid-way through the source.
		strings.Repeat("ю", 5000),
		strings.Repeat("ю\u200b", 5000),
	}
	for i, reason := range reasons {
		normalized := domain.NormalizeReason(reason)
		if err := domain.ValidateReason(normalized); err != nil {
			t.Fatalf("reason %d: ValidateReason after NormalizeReason: %v", i, err)
		}
		if err := domain.ValidateBlockReason(normalized); err != nil {
			t.Fatalf("reason %d: ValidateBlockReason after NormalizeReason: %v", i, err)
		}
	}
}

// --- ExternalID codec ---

// TestGeneratedExternalIDFromBytes checks that every distinct 16-byte random
// value encodes to the generated 22-char wire form and parses back as that
// opaque string.
func TestExternalID_RoundTrip(t *testing.T) {
	t.Parallel()

	cases := [][]byte{
		bytes.Repeat([]byte{0x00}, domain.ExternalIDByteLen),
		bytes.Repeat([]byte{0xff}, domain.ExternalIDByteLen),
		{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15},
		{0xde, 0xad, 0xbe, 0xef, 0x00, 0x11, 0x22, 0x33,
			0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb},
	}
	for _, raw := range cases {
		id, err := domain.GeneratedExternalIDFromBytes(raw)
		if err != nil {
			t.Fatalf("GeneratedExternalIDFromBytes(%x): %v", raw, err)
		}
		s := id.String()
		if len(s) != domain.ExternalIDStringLen {
			t.Fatalf("encoded %q has len %d, want %d", s, len(s), domain.ExternalIDStringLen)
		}
		back, err := domain.ParseExternalID(s)
		if err != nil {
			t.Fatalf("ParseExternalID(%q): %v", s, err)
		}
		if back != id {
			t.Fatalf("round-trip mismatch: %x -> %q -> %q", raw, s, back.String())
		}
	}
}

// TestExternalID_Zero checks the unset zero value reports IsZero and that the
// generated non-zero value does not.
func TestExternalID_Zero(t *testing.T) {
	t.Parallel()
	var zero domain.ExternalID
	if !zero.IsZero() {
		t.Fatal("zero value must report IsZero")
	}
	nonzero, err := domain.GeneratedExternalIDFromBytes(
		[]byte{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	if err != nil {
		t.Fatalf("GeneratedExternalIDFromBytes: %v", err)
	}
	if nonzero.IsZero() {
		t.Fatal("non-zero value must not report IsZero")
	}
}

func TestGeneratedExternalIDFromBytes_WrongLength(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, 15, 17, 32} {
		_, err := domain.GeneratedExternalIDFromBytes(make([]byte, n))
		if !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("len %d: expected ErrInvalid, got %v", n, err)
		}
	}
}

func TestExternalIDFromBytes_Empty(t *testing.T) {
	t.Parallel()
	if _, err := domain.ExternalIDFromBytes(nil); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ExternalIDFromBytes(nil): expected ErrInvalid, got %v", err)
	}
}

func TestParseExternalID_AcceptsOpaqueCallerStrings(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		"order-1",
		"short",
		strings.Repeat("A", 23),
		"standard/alphabet+plus",
		"contains spaces",
	} {
		id, err := domain.ParseExternalID(s)
		if err != nil {
			t.Fatalf("ParseExternalID(%q): %v", s, err)
		}
		if id.String() != s {
			t.Fatalf("ParseExternalID(%q) = %q", s, id.String())
		}
		if err := domain.ValidateExternalID(s); err != nil {
			t.Fatalf("ValidateExternalID(%q): %v", s, err)
		}
	}
}

func TestParseExternalID_Empty(t *testing.T) {
	t.Parallel()
	if _, err := domain.ParseExternalID(""); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ParseExternalID(empty): expected ErrInvalid, got %v", err)
	}
	if err := domain.ValidateExternalID(""); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ValidateExternalID(empty): expected ErrInvalid, got %v", err)
	}
}

// --- Engine id bounds ---

func TestValidateEngineAccountID(t *testing.T) {
	t.Parallel()
	ok := []domain.EngineAccountID{
		domain.EngineAccountID(domain.EngineAccountIDMin),
		1,
		1234567890,
		domain.EngineAccountID(domain.EngineAccountIDMax),
	}
	for _, id := range ok {
		if err := domain.ValidateEngineAccountID(id); err != nil {
			t.Errorf("ValidateEngineAccountID(%d): unexpected error %v", id, err)
		}
	}
	bad := []domain.EngineAccountID{
		0,
		domain.EngineAccountID(domain.EngineAccountIDMax) + 1,
		domain.EngineAccountID(1 << 63),
	}
	for _, id := range bad {
		if err := domain.ValidateEngineAccountID(id); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("ValidateEngineAccountID(%d): expected ErrInvalid, got %v", id, err)
		}
	}
}

func TestValidateEngineAssetID(t *testing.T) {
	t.Parallel()
	ok := []domain.EngineAssetID{
		domain.EngineAssetID(domain.EngineAssetIDMin),
		1,
		1234567890,
		domain.EngineAssetID(domain.EngineAssetIDMax),
	}
	for _, id := range ok {
		if err := domain.ValidateEngineAssetID(id); err != nil {
			t.Errorf("ValidateEngineAssetID(%d): unexpected error %v", id, err)
		}
	}
	bad := []domain.EngineAssetID{
		0,
		domain.EngineAssetID(domain.EngineAssetIDMax) + 1,
		domain.EngineAssetID(1 << 63),
	}
	for _, id := range bad {
		if err := domain.ValidateEngineAssetID(id); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("ValidateEngineAssetID(%d): expected ErrInvalid, got %v", id, err)
		}
	}
}

func TestAssetEngineIDIsNotSerialized(t *testing.T) {
	t.Parallel()

	payload, err := json.Marshal(domain.Asset{
		Code:          "AAPL",
		Title:         "Apple Inc.",
		AssetClass:    "equity",
		EngineAssetID: domain.EngineAssetID(domain.EngineAssetIDMin),
	})
	if err != nil {
		t.Fatalf("Marshal Asset: %v", err)
	}
	const want = `{"Code":"AAPL","Title":"Apple Inc.","AssetClass":"equity"}`
	if string(payload) != want {
		t.Fatalf("Asset JSON = %s, want %s", payload, want)
	}
}

func TestSpotFundsPnlBoundsAxisIsSerialized(t *testing.T) {
	t.Parallel()

	limit := domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
		Axis:       domain.SpotFundsPnlAxisUnrealized,
		Scope:      domain.ScopeGlobal,
		Currency:   "USD",
		LowerBound: "-1000",
	}
	payload, err := json.Marshal(limit)
	if err != nil {
		t.Fatalf("Marshal LimitSpotFundsPnlBounds: %v", err)
	}
	const want = `{"Mode":"reject","Axis":"unrealized","Scope":"global","Account":"",` +
		`"AccountGroup":"","Currency":"USD","LowerBound":"-1000",` +
		`"UpperBound":""}`
	if string(payload) != want {
		t.Fatalf("LimitSpotFundsPnlBounds JSON = %s, want %s", payload, want)
	}
	var decoded domain.LimitSpotFundsPnlBounds
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("Unmarshal LimitSpotFundsPnlBounds: %v", err)
	}
	if decoded != limit {
		t.Fatalf("decoded = %+v, want %+v", decoded, limit)
	}

	limit.Axis = ""
	payload, err = json.Marshal(limit)
	if err != nil {
		t.Fatalf("Marshal LimitSpotFundsPnlBounds without axis: %v", err)
	}
	if strings.Contains(string(payload), "Axis") {
		t.Fatalf("a barrier without an axis encodes one: %s", payload)
	}
}

func TestValidateEngineGroupID(t *testing.T) {
	t.Parallel()
	ok := []domain.EngineGroupID{
		domain.EngineGroupID(domain.EngineGroupIDMin),
		1,
		65535,
		domain.EngineGroupID(domain.EngineGroupIDMax),
	}
	for _, id := range ok {
		if err := domain.ValidateEngineGroupID(id); err != nil {
			t.Errorf("ValidateEngineGroupID(%d): unexpected error %v", id, err)
		}
	}
	if err := domain.ValidateEngineGroupID(0); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("ValidateEngineGroupID(0): expected ErrInvalid, got %v", err)
	}
}

func TestExecutionReportRequiresEngine(t *testing.T) {
	t.Parallel()

	valid := []struct {
		name           string
		in             domain.ExecutionReportInput
		requiresEngine bool
	}{
		{
			name: "workflow without settlement fields",
			in: domain.ExecutionReportInput{
				OrderStatus: domain.OrderStatusAccepted,
			},
		},
		{
			name: "workflow keeps oddly scaled leaves DB-only",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "1.23000",
				OrderStatus:    domain.OrderStatusCommitted,
			},
		},
		{
			name: "fill",
			in: domain.ExecutionReportInput{
				FillQuantity:   "1",
				FillPrice:      "100",
				LeavesQuantity: "0",
				OrderStatus:    domain.OrderStatusFilled,
			},
			requiresEngine: true,
		},
		{
			name: "workflow commission does not require leaves",
			in: domain.ExecutionReportInput{
				Commission: &domain.Commission{
					Amount:   "-1",
					Currency: "USD",
				},
				OrderStatus: domain.OrderStatusAccepted,
			},
			requiresEngine: true,
		},
		{
			name: "terminal without fill",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "2",
				LockPrice:      "-100",
				OrderStatus:    domain.OrderStatusCancelled,
			},
			requiresEngine: true,
		},
		{
			name: "terminal cancellation without leaves",
			in: domain.ExecutionReportInput{
				OrderStatus: domain.OrderStatusCancelled,
			},
			requiresEngine: true,
		},
		{
			name: "terminal rejected defers leaves to the node",
			in: domain.ExecutionReportInput{
				OrderStatus: domain.OrderStatusRejected,
			},
			requiresEngine: true,
		},
		{
			name: "terminal rolled back defers leaves to the node",
			in: domain.ExecutionReportInput{
				OrderStatus: domain.OrderStatusRolledBack,
			},
			requiresEngine: true,
		},
		{
			name: "workflow status with commission routes through engine",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "2",
				Commission: &domain.Commission{
					Amount:   "-0.12",
					Currency: "USD",
				},
				OrderStatus: domain.OrderStatusAccepted,
			},
			requiresEngine: true,
		},
		{
			name: "submitted status with commission routes through engine",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "2",
				Commission: &domain.Commission{
					Amount:   "-0.12",
					Currency: "USD",
				},
				OrderStatus: domain.OrderStatusSubmitted,
			},
			requiresEngine: true,
		},
		{
			name: "committed status with commission routes through engine",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "2",
				Commission: &domain.Commission{
					Amount:   "-0.12",
					Currency: "USD",
				},
				OrderStatus: domain.OrderStatusCommitted,
			},
			requiresEngine: true,
		},
		{
			name: "terminal without fill with commission",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "2",
				Commission: &domain.Commission{
					Amount:   "-0.12",
					Currency: "USD",
				},
				OrderStatus: domain.OrderStatusCancelled,
			},
			requiresEngine: true,
		},
		{
			name: "workflow status without leaves stays DB-only",
			in: domain.ExecutionReportInput{
				OrderStatus: domain.OrderStatusSubmitted,
			},
		},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := domain.ExecutionReportRequiresEngine(tc.in)
			if err != nil {
				t.Fatalf("ExecutionReportRequiresEngine: %v", err)
			}
			if got != tc.requiresEngine {
				t.Fatalf("requires engine = %t, want %t", got, tc.requiresEngine)
			}
		})
	}

	invalid := []struct {
		name string
		in   domain.ExecutionReportInput
	}{
		{
			name: "invalid status",
			in: domain.ExecutionReportInput{
				OrderStatus: domain.OrderStatus("unknown"),
			},
		},
		{
			name: "one-sided fill",
			in: domain.ExecutionReportInput{
				FillQuantity: "1",
				OrderStatus:  domain.OrderStatusFilled,
			},
		},
		{
			name: "fill status without fill",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "0",
				OrderStatus:    domain.OrderStatusPartiallyFilled,
			},
		},
		{
			name: "commission-only partially filled status",
			in: domain.ExecutionReportInput{
				Commission:  &domain.Commission{Amount: "1", Currency: "USD"},
				OrderStatus: domain.OrderStatusPartiallyFilled,
			},
		},
		{
			name: "commission-only filled status",
			in: domain.ExecutionReportInput{
				Commission:  &domain.Commission{Amount: "1", Currency: "USD"},
				OrderStatus: domain.OrderStatusFilled,
			},
		},
		{
			name: "workflow with fill",
			in: domain.ExecutionReportInput{
				FillQuantity:   "1",
				FillPrice:      "100",
				LeavesQuantity: "0",
				OrderStatus:    domain.OrderStatusSubmitted,
			},
		},
		{
			name: "terminal filled report with fill without leaves",
			in: domain.ExecutionReportInput{
				FillQuantity: "1",
				FillPrice:    "100",
				OrderStatus:  domain.OrderStatusFilled,
			},
		},
		{
			name: "partial fill without leaves",
			in: domain.ExecutionReportInput{
				FillQuantity: "1",
				FillPrice:    "100",
				OrderStatus:  domain.OrderStatusPartiallyFilled,
			},
		},
		{
			name: "cancelled report with fill",
			in: domain.ExecutionReportInput{
				FillQuantity:   "1",
				FillPrice:      "100",
				LeavesQuantity: "0",
				OrderStatus:    domain.OrderStatusCancelled,
			},
		},
		{
			name: "rejected report with fill",
			in: domain.ExecutionReportInput{
				FillQuantity:   "1",
				FillPrice:      "100",
				LeavesQuantity: "0",
				OrderStatus:    domain.OrderStatusRejected,
			},
		},
		{
			name: "rolled back report with fill",
			in: domain.ExecutionReportInput{
				FillQuantity:   "1",
				FillPrice:      "100",
				LeavesQuantity: "0",
				OrderStatus:    domain.OrderStatusRolledBack,
			},
		},
		{
			name: "workflow with lock price",
			in: domain.ExecutionReportInput{
				LockPrice:   "100",
				OrderStatus: domain.OrderStatusAccepted,
			},
		},
		{
			name: "workflow with opaque lock",
			in: domain.ExecutionReportInput{
				Lock:        []byte{1},
				OrderStatus: domain.OrderStatusCommitted,
			},
		},
		{
			name: "commission workflow with lock price",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "1",
				LockPrice:      "100",
				Commission: &domain.Commission{
					Amount:   "-1",
					Currency: "USD",
				},
				OrderStatus: domain.OrderStatusAccepted,
			},
		},
		{
			name: "terminal with one-sided commission",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "1",
				Commission: &domain.Commission{
					Amount: "-1",
				},
				OrderStatus: domain.OrderStatusCancelled,
			},
		},
		{
			name: "workflow with malformed leaves",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "not-a-number",
				OrderStatus:    domain.OrderStatusCommitted,
			},
		},
		{
			name: "workflow with negative leaves",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "-1",
				OrderStatus:    domain.OrderStatusCommitted,
			},
		},
		{
			name: "workflow with exponent leaves",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "1e3",
				OrderStatus:    domain.OrderStatusCommitted,
			},
		},
		{
			name: "workflow with padded leaves",
			in: domain.ExecutionReportInput{
				LeavesQuantity: " 1 ",
				OrderStatus:    domain.OrderStatusCommitted,
			},
		},
		{
			name: "terminal with padded lock price",
			in: domain.ExecutionReportInput{
				LockPrice:   " 100 ",
				OrderStatus: domain.OrderStatusCancelled,
			},
		},
		{
			name: "terminal with exponent lock price",
			in: domain.ExecutionReportInput{
				LockPrice:   "1e3",
				OrderStatus: domain.OrderStatusCancelled,
			},
		},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := domain.ExecutionReportRequiresEngine(tc.in); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("ExecutionReportRequiresEngine error = %v, want ErrInvalid", err)
			}
		})
	}

	_, err := domain.ExecutionReportRequiresEngine(domain.ExecutionReportInput{
		Commission:  &domain.Commission{Amount: "-1"},
		OrderStatus: domain.OrderStatusCancelled,
	})
	if !errors.Is(err, domain.ErrInvalid) ||
		!strings.Contains(err.Error(), "commission amount and currency") {
		t.Fatalf("one-sided commission error = %v, want commission error", err)
	}
}

// TestValidationMetadata pins that an execution-report refusal naming one
// request member carries its JSON pointer and constraint.
func TestValidationMetadata(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		in         domain.ExecutionReportInput
		want       string
		constraint string
	}{
		{
			name:       "missing status",
			in:         domain.ExecutionReportInput{},
			want:       "/status",
			constraint: "required",
		},
		{
			name:       "unsupported status",
			in:         domain.ExecutionReportInput{OrderStatus: "nope"},
			want:       "/status",
			constraint: "format",
		},
		{
			name: "filled without quantity",
			in: domain.ExecutionReportInput{
				OrderStatus: domain.OrderStatusFilled,
			},
			want:       "/quantity",
			constraint: "required_for_status",
		},
		{
			name: "partially filled without quantity",
			in: domain.ExecutionReportInput{
				OrderStatus: domain.OrderStatusPartiallyFilled,
			},
			want:       "/quantity",
			constraint: "required_for_status",
		},
		{
			name: "one-sided commission",
			in: domain.ExecutionReportInput{
				Commission:  &domain.Commission{Amount: "-1"},
				OrderStatus: domain.OrderStatusCancelled,
			},
			want:       "/commission",
			constraint: "paired_fields",
		},
		{
			name: "empty commission pair",
			in: domain.ExecutionReportInput{
				Commission:  &domain.Commission{},
				OrderStatus: domain.OrderStatusCancelled,
			},
			want:       "/commission",
			constraint: "required",
		},
		{
			name: "fill without leaves",
			in: domain.ExecutionReportInput{
				FillQuantity: "1",
				FillPrice:    "100",
				OrderStatus:  domain.OrderStatusFilled,
			},
			want:       "/leavesQuantity",
			constraint: "required",
		},
		{
			name: "malformed leaves",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "not-a-number",
				OrderStatus:    domain.OrderStatusCancelled,
			},
			want:       "/leavesQuantity",
			constraint: "format",
		},
		{
			name: "malformed lock price",
			in: domain.ExecutionReportInput{
				LockPrice:   "1e3",
				OrderStatus: domain.OrderStatusCancelled,
			},
			want:       "/lockPrice",
			constraint: "format",
		},
		{
			name: "report-wide refusal names no member",
			in: domain.ExecutionReportInput{
				FillQuantity: "1",
				OrderStatus:  domain.OrderStatusFilled,
			},
			want:       "",
			constraint: "execution_report",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := domain.ExecutionReportRequiresEngine(tc.in)
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("error = %v, want ErrInvalid", err)
			}
			if got := domain.ValidationPointer(err); got != tc.want {
				t.Fatalf("pointer = %q, want %q (error %v)", got, tc.want, err)
			}
			if got := domain.ValidationConstraint(err); got != tc.constraint {
				t.Fatalf("constraint = %q, want %q (error %v)", got, tc.constraint, err)
			}
		})
	}
}

// TestValidationMetadataIgnoresOtherErrors pins that the accessors are safe on
// ordinary errors and nil.
func TestValidationMetadataIgnoresOtherErrors(t *testing.T) {
	t.Parallel()
	if got := domain.ValidationPointer(domain.ErrInvalid); got != "" {
		t.Fatalf("pointer = %q, want empty for a plain error", got)
	}
	if got := domain.ValidationPointer(nil); got != "" {
		t.Fatalf("pointer = %q, want empty for no error", got)
	}
	if got := domain.ValidationConstraint(domain.ErrInvalid); got != "" {
		t.Fatalf("constraint = %q, want empty for a plain error", got)
	}
	if got := domain.ValidationConstraint(nil); got != "" {
		t.Fatalf("constraint = %q, want empty for no error", got)
	}
}

// TestOrderStatusTerminal pins the single membership test that decides both the
// order's final lifecycle state and the release of its remaining reservation.
func TestOrderStatusTerminal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status domain.OrderStatus
		want   bool
	}{
		{status: domain.OrderStatusCancelled, want: true},
		{status: domain.OrderStatusRejected, want: true},
		{status: domain.OrderStatusRolledBack, want: true},
		{status: domain.OrderStatusFilled, want: true},
		{status: domain.OrderStatusSubmitted},
		{status: domain.OrderStatusAccepted},
		{status: domain.OrderStatusCommitted},
		{status: domain.OrderStatusPartiallyFilled},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			t.Parallel()
			if got := domain.OrderStatusTerminal(tc.status); got != tc.want {
				t.Fatalf(
					"OrderStatusTerminal(%q) = %t, want %t",
					tc.status,
					got,
					tc.want,
				)
			}
		})
	}
}

func TestAddEngineAmountsNilParser(t *testing.T) {
	if _, err := domain.AddEngineAmounts[param.PositionSize]("1", "2", nil); err == nil || !strings.Contains(err.Error(), "missing amount parser") {
		t.Fatalf("want missing amount parser error, got %v", err)
	}
}

func TestAddEngineAmountsErrors(t *testing.T) {
	for _, tc := range []struct{ base, delta, step string }{
		{"1e2", "1", "base"},
		{"bad", "1", "base"},
		{"1", "1e2", "delta"},
		{"1", "bad", "delta"},
		{"79228162514264337593543950335", "1", "sum"},
	} {
		_, err := domain.AddEngineAmounts(tc.base, tc.delta, param.NewPositionSizeFromString)
		checkInternalAmountError(t, tc.base, tc.delta, tc.step, err)
	}
}

func TestApplyReservationDeltaInvalidStoredQuantity(t *testing.T) {
	_, err := domain.ApplyReservationDelta("1e3", "")
	if err == nil || errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("stored reservation = %v, want internal error", err)
	}
}

func TestReservationUpdateErrors(t *testing.T) {
	for _, tc := range []struct{ stored, delta, want string }{
		{"-1", "1", "stored reservation"},
		{"2", "bad", "reservation delta"},
		{"2", "1e2", "reservation delta"},
		{"79228162514264337593543950335", "1", "update reservation"},
	} {
		_, err := domain.ApplyReservationDelta(tc.stored, tc.delta)
		checkInternalAmountError(t, tc.stored, tc.delta, tc.want, err)
	}
}

func checkInternalAmountError(t *testing.T, base, delta, step string, err error) {
	t.Helper()
	if err == nil || !strings.HasPrefix(err.Error(), step+":") {
		t.Errorf("%s + %s: got %v, want %s error", base, delta, err, step)
	} else if errors.Is(err, domain.ErrInvalid) {
		t.Errorf("%s + %s: got %v, want no caller fault", base, delta, err)
	} else if errors.Unwrap(err) != nil {
		t.Errorf("%s + %s: got %v, want internal error", base, delta, err)
	}
}

// TestParseOpenQuantity pins the source split: one syntax check serves caller
// input and Officer's own stored state, and only the caller-facing wrapper
// blames the caller with ErrInvalid.
func TestParseOpenQuantity(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"1e5", " 1 ", "-1", "abc", ""} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			if _, err := domain.ParseOpenQuantity(value); err == nil {
				t.Fatalf("ParseOpenQuantity(%q) succeeded", value)
			} else if errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("ParseOpenQuantity(%q) = %v, want no caller fault", value, err)
			}
			if err := domain.ValidateLeavesQuantity(value); !errors.Is(
				err, domain.ErrInvalid,
			) {
				t.Fatalf("ValidateLeavesQuantity(%q) = %v, want ErrInvalid", value, err)
			}
		})
	}
	parsed, err := domain.ParseOpenQuantity("1.50")
	if err != nil || parsed.String() != "1.5" {
		t.Fatalf("ParseOpenQuantity(1.50) = %v, %v", parsed, err)
	}
}

// --- LimitRate ---

func TestLimitRate_Validate(t *testing.T) {
	t.Parallel()

	ok := []struct {
		name  string
		limit domain.LimitRate
	}{
		{"broker", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeBroker, MaxOrders: 100, Window: time.Second}},
		{"asset", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeAsset, Asset: "AAPL", MaxOrders: 1, Window: 24 * time.Hour}},
		{"account", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeAccount, Account: "acc-1",
			MaxOrders: 1_000_000_000, Window: 500 * time.Millisecond}},
		{"account_asset", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeAccountAsset, Account: "acc-1", Asset: "MSFT",
			MaxOrders: 50, Window: time.Minute}},
		// Officer enforces axis presence only; the asset/account format is parsed
		// and rejected downstream by the engine barrier build, so an interior-space
		// or over-length asset passes Officer's scope/axes check.
		{"asset whitespace", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeAsset, Asset: "B T C",
			MaxOrders: 10, Window: time.Second}},
		{"asset over 32", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeAsset, Asset: strings.Repeat("X", 33),
			MaxOrders: 10, Window: time.Second}},
	}
	for _, tc := range ok {
		t.Run("ok/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := tc.limit.Validate(); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	bad := []struct {
		name  string
		limit domain.LimitRate
	}{
		{"max_orders zero", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeBroker, MaxOrders: 0, Window: time.Second}},
		{"max_orders over 1e9", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeBroker, MaxOrders: 1_000_000_001, Window: time.Second}},
		{"window zero", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeBroker, MaxOrders: 10, Window: 0}},
		{"window negative", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeBroker, MaxOrders: 10, Window: -time.Second}},
		{"window over 24h", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeBroker, MaxOrders: 10, Window: 25 * time.Hour}},
		{"scope account_asset missing asset", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeAccountAsset, Account: "acc-1",
			MaxOrders: 10, Window: time.Second}},
		{"scope broker with account", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeBroker, Account: "acc-1",
			MaxOrders: 10, Window: time.Second}},
		{"scope asset missing asset", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeAsset, MaxOrders: 10, Window: time.Second}},
		{"account missing for account scope", domain.LimitRate{Mode: domain.RuleModeReject,
			Scope: domain.ScopeAccount, MaxOrders: 10, Window: time.Second}},
	}
	for _, tc := range bad {
		t.Run("err/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := tc.limit.Validate(); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
		})
	}
}

// --- LimitOrderSize ---

func TestLimitOrderSize_Validate(t *testing.T) {
	t.Parallel()

	ok := []struct {
		name  string
		limit domain.LimitOrderSize
	}{
		{"broker max_quantity only", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeBroker, MaxQuantity: "100"}},
		{"broker max_notional only", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeBroker, MaxNotional: "50000.5"}},
		{"broker both", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeBroker, MaxQuantity: "1", MaxNotional: "999"}},
		{"underlying asset", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeUnderlyingAsset, Asset: "MSFT", MaxQuantity: "0.5"}},
		{"settlement asset", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeSettlementAsset, Asset: "USD", MaxNotional: "500"}},
		{"account underlying asset", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeAccountUnderlyingAsset, Account: "acc-1", Asset: "AAPL",
			MaxQuantity: "1"}},
		{"account settlement asset", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeAccountSettlementAsset, Account: "acc-1", Asset: "USD",
			MaxNotional: "999"}},
	}
	for _, tc := range ok {
		t.Run("ok/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := tc.limit.Validate(); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	bad := []struct {
		name  string
		limit domain.LimitOrderSize
	}{
		{"neither kind", domain.LimitOrderSize{Mode: domain.RuleModeReject, Scope: domain.ScopeBroker}},
		{"max_quantity zero", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeBroker, MaxQuantity: "0"}},
		{"max_notional negative", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeBroker, MaxNotional: "-1"}},
		{"scope account not allowed", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeAccount, Account: "acc-1", MaxQuantity: "1"}},
		{"generic asset scope not allowed", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeAsset, Asset: "AAPL", MaxQuantity: "1"}},
		{"underlying missing quantity", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeUnderlyingAsset, Asset: "AAPL", MaxNotional: "10"}},
		{"underlying carries notional", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeUnderlyingAsset, Asset: "AAPL",
			MaxQuantity: "1", MaxNotional: "10"}},
		{"settlement missing notional", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeSettlementAsset, Asset: "USD", MaxQuantity: "1"}},
		{"settlement carries quantity", domain.LimitOrderSize{
			Mode:  domain.RuleModeReject,
			Scope: domain.ScopeSettlementAsset, Asset: "USD",
			MaxQuantity: "1", MaxNotional: "10"}},
	}
	for _, tc := range bad {
		t.Run("err/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := tc.limit.Validate(); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
		})
	}
}

func TestLimitOrderSize_ValidateMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		mode  domain.RuleMode
		valid bool
	}{
		{"reject", domain.RuleModeReject, true},
		{"review_without_hold", domain.RuleModeReviewWithoutHold, true},
		{"empty", "", false},
		{"review_with_hold", domain.RuleModeReviewWithHold, true},
		{"unknown", "unknown", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limit := domain.LimitOrderSize{Mode: tc.mode, Scope: domain.ScopeBroker, MaxQuantity: "10"}
			err := limit.Validate()
			if tc.valid {
				if err != nil {
					t.Fatalf("Validate(%q): %v", tc.mode, err)
				}
				return
			}
			if !errors.Is(err, domain.ErrInvalid) || domain.ValidationPointer(err) != "/mode" {
				t.Fatalf("Validate(%q) = %v, pointer %q; want ErrInvalid on /mode", tc.mode, err, domain.ValidationPointer(err))
			}
		})
	}
}

func TestLimitPositionValidate(t *testing.T) {
	t.Parallel()
	base := domain.LimitPosition{Mode: domain.RuleModeReject,
		Scope: domain.ScopeAccountAsset, Account: "acc-1", Asset: "AAPL", MaxPosition: "100",
	}
	// Each ceiling is judged alone and beside a valid other one.
	forms := []struct {
		name, pointer, field string
		with                 func(value string) domain.LimitPosition
	}{
		{"max position only", "/maxPosition", "max_position", func(value string) domain.LimitPosition {
			limit := base
			limit.MaxPosition = value
			return limit
		}},
		{"max short only", "/maxShort", "max_short", func(value string) domain.LimitPosition {
			limit := base
			limit.MaxPosition, limit.MaxShort = "", value
			return limit
		}},
		{"max position beside max short", "/maxPosition", "max_position", func(value string) domain.LimitPosition {
			limit := base
			limit.MaxPosition, limit.MaxShort = value, "10"
			return limit
		}},
		{"max short beside max position", "/maxShort", "max_short", func(value string) domain.LimitPosition {
			limit := base
			limit.MaxShort = value
			return limit
		}},
	}
	for _, form := range forms {
		for _, value := range []string{
			"100", "10.00000001", "0", "0.1234567890123456789012345678", "+010.50",
		} {
			t.Run("valid/"+form.name+"/"+value, func(t *testing.T) {
				if err := form.with(value).Validate(); err != nil {
					t.Fatalf("Validate(%q): %v", value, err)
				}
			})
		}
		for _, tc := range []struct {
			name, value, constraint string
		}{
			{"negative", "-0.01", "range"},
			{"negative zero", "-0", "range"},
			{"negative fractional zero", "-0.00", "range"},
			{"not decimal", "no", "decimal"},
			{"leading space", " 1", "decimal"},
			{"trailing space", "1 ", "decimal"},
			{"too precise", "0.12345678901234567890123456789", "decimal"},
			{"out of range", "79228162514264337593543950336", "decimal"},
			{"exponent", "1e3", "decimal"},
			{"signed exponent", "1E+2", "decimal"},
			{"excess fractional zeros", "1.00000000000000000000000000000000", "decimal"},
		} {
			t.Run(form.name+"/"+tc.name, func(t *testing.T) {
				err := form.with(tc.value).Validate()
				if !errors.Is(err, domain.ErrInvalid) {
					t.Fatalf("Validate(%q) = %v, want ErrInvalid", tc.value, err)
				}
				if got := domain.ValidationPointer(err); got != form.pointer {
					t.Fatalf("pointer = %q, want %s", got, form.pointer)
				}
				if got := domain.ValidationConstraint(err); got != tc.constraint {
					t.Fatalf("constraint = %q, want %q", got, tc.constraint)
				}
				if !strings.HasPrefix(err.Error(), form.field) {
					t.Fatalf("message = %q, want it to name %s", err, form.field)
				}
			})
		}
	}
	t.Run("neither ceiling", func(t *testing.T) {
		limit := base
		limit.MaxPosition = ""
		err := limit.Validate()
		if !errors.Is(err, domain.ErrInvalid) ||
			err.Error() != "position_limit requires at least max_position or max_short: invalid" {
			t.Fatalf("Validate = %v, want the both-unset refusal", err)
		}
		if pointer, constraint := domain.ValidationPointer(err), domain.ValidationConstraint(err); pointer != "" || constraint != "" {
			t.Fatalf("pointer %q, constraint %q; want neither ceiling blamed", pointer, constraint)
		}
	})
	for _, scope := range []domain.LimitScope{
		"", domain.ScopeBroker, domain.ScopeGlobal, domain.ScopeAccount, domain.ScopeAsset,
		domain.ScopeAccountGroup, domain.ScopeUnderlyingAsset, domain.ScopeSettlementAsset,
		domain.ScopeAccountUnderlyingAsset, domain.ScopeAccountSettlementAsset,
	} {
		t.Run("scope/"+string(scope), func(t *testing.T) {
			limit := base
			limit.Scope = scope
			err := limit.Validate()
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("Validate(scope=%q) = %v, want ErrInvalid", scope, err)
			}
			if got := domain.ValidationPointer(err); got != "/scope" {
				t.Fatalf("pointer = %q, want /scope", got)
			}
			if got := domain.ValidationConstraint(err); got != "enum" {
				t.Fatalf("constraint = %q, want enum", got)
			}
		})
	}
	for _, axis := range []string{"account", "asset"} {
		t.Run("missing/"+axis, func(t *testing.T) {
			limit := base
			if axis == "account" {
				limit.Account = ""
			} else {
				limit.Asset = ""
			}
			err := limit.Validate()
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("Validate(missing %s) = %v, want ErrInvalid", axis, err)
			}
			if got := domain.ValidationPointer(err); got != "/"+axis {
				t.Fatalf("pointer = %q, want /%s", got, axis)
			}
			if got := domain.ValidationConstraint(err); got != "required" {
				t.Fatalf("constraint = %q, want required", got)
			}
		})
	}
}

func TestIsSpotFundsSettingPolicy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		policy string
		want   bool
	}{
		{domain.PolicyRateLimit, false},
		{domain.PolicyOrderSizeLimit, false},
		{domain.PolicyPositionLimit, true},
		{domain.PolicySpotFundsPnlBoundsKillSwitch, true},
		{domain.PolicySpotFundsUnrealizedPnlBoundsKillSwitch, true},
		{domain.PolicySpotFundsTotalPnlBoundsKillSwitch, true},
		{domain.PolicySpotFundsLimitMode, false},
		{"", false},
		{"unknown", false},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			if got := domain.IsSpotFundsSettingPolicy(tc.policy); got != tc.want {
				t.Fatalf("IsSpotFundsSettingPolicy(%q) = %v, want %v", tc.policy, got, tc.want)
			}
		})
	}
}

func TestLimitOrderSize_EitherOrValidationUsesRequestRoot(t *testing.T) {
	t.Parallel()

	err := (domain.LimitOrderSize{Mode: domain.RuleModeReject, Scope: domain.ScopeBroker}).Validate()
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("neither ceiling: error = %v, want ErrInvalid", err)
	}
	if got := domain.ValidationPointer(err); got != "" {
		t.Fatalf("neither ceiling: pointer = %q, want request root", got)
	}
	if got := domain.ValidationConstraint(err); got != "" {
		t.Fatalf("neither ceiling: constraint = %q, want empty", got)
	}

}

func TestLimitSpotFundsPnlBounds_Validate(t *testing.T) {
	t.Parallel()

	ok := []struct {
		name  string
		limit domain.LimitSpotFundsPnlBounds
	}{
		{"global", domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:       domain.SpotFundsPnlAxisRealized,
			Scope:      domain.ScopeGlobal,
			Currency:   "USD",
			LowerBound: "-1000",
		}},
		{"account_group", domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:         domain.SpotFundsPnlAxisRealized,
			Scope:        domain.ScopeAccountGroup,
			AccountGroup: "desk-a",
			Currency:     "USD",
			UpperBound:   "500",
		}},
		{"account", domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:       domain.SpotFundsPnlAxisRealized,
			Scope:      domain.ScopeAccount,
			Account:    "acc-1",
			Currency:   "USD",
			LowerBound: "-100",
			UpperBound: "100",
		}},
	}
	for _, tc := range ok {
		t.Run("ok/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := tc.limit.Validate(); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	bad := []struct {
		name  string
		limit domain.LimitSpotFundsPnlBounds
	}{
		{"missing group", domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:       domain.SpotFundsPnlAxisRealized,
			Scope:      domain.ScopeAccountGroup,
			Currency:   "USD",
			LowerBound: "-1",
		}},
		{"account group on account rejected", domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:         domain.SpotFundsPnlAxisRealized,
			Scope:        domain.ScopeAccount,
			Account:      "acc-1",
			AccountGroup: "desk-a",
			Currency:     "USD",
			LowerBound:   "-1",
		}},
		{"neither bound", domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:     domain.SpotFundsPnlAxisRealized,
			Scope:    domain.ScopeGlobal,
			Currency: "USD",
		}},
		{"lower greater than upper", domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:       domain.SpotFundsPnlAxisRealized,
			Scope:      domain.ScopeGlobal,
			Currency:   "USD",
			LowerBound: "10",
			UpperBound: "1",
		}},
		{"global missing currency", domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:       domain.SpotFundsPnlAxisRealized,
			Scope:      domain.ScopeGlobal,
			LowerBound: "-1",
		}},
		{"account group missing currency", domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:         domain.SpotFundsPnlAxisRealized,
			Scope:        domain.ScopeAccountGroup,
			AccountGroup: "desk-a",
			LowerBound:   "-1",
		}},
		{"account missing currency", domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:       domain.SpotFundsPnlAxisRealized,
			Scope:      domain.ScopeAccount,
			Account:    "acc-1",
			LowerBound: "-1",
		}},
	}
	for _, tc := range bad {
		t.Run("err/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := tc.limit.Validate(); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
		})
	}
}

func TestLimitSpotFundsPnlBounds_EitherOrValidationUsesRequestRoot(t *testing.T) {
	t.Parallel()

	err := (domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
		Axis:  domain.SpotFundsPnlAxisRealized,
		Scope: domain.ScopeGlobal, Currency: "USD",
	}).Validate()
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("neither bound: error = %v, want ErrInvalid", err)
	}
	if got := domain.ValidationPointer(err); got != "" {
		t.Fatalf("neither bound: pointer = %q, want request root", got)
	}
	if got := domain.ValidationConstraint(err); got != "" {
		t.Fatalf("neither bound: constraint = %q, want empty", got)
	}

	err = (domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
		Axis:       domain.SpotFundsPnlAxisRealized,
		Scope:      domain.ScopeGlobal,
		Currency:   "USD",
		LowerBound: "10",
		UpperBound: "1",
	}).Validate()
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("inverted bounds: error = %v, want ErrInvalid", err)
	}
	if got := domain.ValidationPointer(err); got != "" {
		t.Fatalf("inverted bounds: pointer = %q, want request root", got)
	}
	if got := domain.ValidationConstraint(err); got != "" {
		t.Fatalf("inverted bounds: constraint = %q, want empty", got)
	}
}

// TestLimitSpotFundsPnlBounds_ValidateRefusesHugeExponent refuses a bound
// written with an exponent the comparison of the two bounds would rescale by -
// compared as written, "-1e-2000000000" and "0" build 10^2000000000 - as a
// validation error on the field it came from, before the bounds are compared,
// and within a second, so a comparison that builds the power fails the test
// after it returns; a call that never returns is left to go test's -timeout.
func TestLimitSpotFundsPnlBounds_ValidateRefusesHugeExponent(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		lower, upper, pointer string
	}{
		"lower bound": {"-1e-2000000000", "0", "/lowerBound"},
		"upper bound": {"0", "1e-2000000000", "/upperBound"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var err error
			requireWithinASecond(t, "Validate", func() {
				err = (domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
					Axis:  domain.SpotFundsPnlAxisRealized,
					Scope: domain.ScopeGlobal, Currency: "USD",
					LowerBound: tc.lower, UpperBound: tc.upper,
				}).Validate()
			})
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("Validate = %v, want ErrInvalid", err)
			}
			if got := domain.ValidationPointer(err); got != tc.pointer {
				t.Fatalf("pointer = %q, want %q", got, tc.pointer)
			}
			if got := domain.ValidationConstraint(err); got != "decimal" {
				t.Fatalf("constraint = %q, want decimal", got)
			}
		})
	}
}

// TestLimitSpotFundsPnlBounds_ValidateTakesEngineWritingsOnly accepts, as
// either bound, a decimal written the way the engine's exact parser reads it,
// and refuses one that parser does not take -
// in exponent notation, with a sign after its point, with more than 28 digits
// after its point, or with digits that, read as one integer, do not fit in 96
// bits, also when trailing zeros alone take it past a limit - as a decimal
// validation error on the field it came from.
func TestLimitSpotFundsPnlBounds_ValidateTakesEngineWritingsOnly(t *testing.T) {
	t.Parallel()
	// The largest digits an engine decimal holds, 2^96 - 1.
	const maxDigits = "79228162514264337593543950335"
	for _, tc := range []struct {
		value    string
		accepted bool
	}{
		{"-100", true},
		{"100.5", true},
		{"-0.0001", true},
		{"+5", true},
		{".5", true},
		{"5.", true},
		{"-0", true},
		{"0." + strings.Repeat("0", 27) + "1", true},
		{maxDigits, true},
		{maxDigits[:1] + "." + maxDigits[1:], true},
		{"-1e2", false},
		{"1E2", false},
		{"1.5e-3", false},
		{".-5", false},
		{"1." + strings.Repeat("0", 29), false},
		{"0." + strings.Repeat("0", 29), false},
		{"10." + strings.Repeat("0", 28), false},
		{maxDigits + ".0", false},
	} {
		for _, bound := range []struct {
			name, pointer, lower, upper string
		}{
			{"lower", "/lowerBound", tc.value, ""},
			{"upper", "/upperBound", "", tc.value},
		} {
			t.Run(bound.name+"="+tc.value, func(t *testing.T) {
				t.Parallel()
				err := (domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
					Axis:  domain.SpotFundsPnlAxisRealized,
					Scope: domain.ScopeGlobal, Currency: "USD",
					LowerBound: bound.lower, UpperBound: bound.upper,
				}).Validate()
				if tc.accepted {
					if err != nil {
						t.Fatalf("Validate = %v, want nil", err)
					}
					return
				}
				if _, parseErr := domain.ParseEngineDecimal(tc.value); parseErr == nil {
					t.Fatalf("ParseEngineDecimal(%q) = %v, want an error", tc.value, parseErr)
				}
				if !errors.Is(err, domain.ErrInvalid) ||
					domain.ValidationPointer(err) != bound.pointer ||
					domain.ValidationConstraint(err) != "decimal" {
					t.Fatalf("Validate = %v, want a decimal validation error at %s", err, bound.pointer)
				}
			})
		}
	}
}

// --- Audit categories ---

func TestAuditAction_Category(t *testing.T) {
	t.Parallel()
	categories := map[domain.AuditAction]domain.AuditCategory{
		domain.AuditActionSubmitOrder:        domain.AuditCategoryTrading,
		domain.AuditActionSubmitDropCopy:     domain.AuditCategoryTrading,
		domain.AuditActionExecutionReport:    domain.AuditCategoryTrading,
		domain.AuditActionConfirmOrderReview: domain.AuditCategoryControl,
		domain.AuditActionCancelOrderReview:  domain.AuditCategoryControl,
		domain.AuditActionForceOrderReview:   domain.AuditCategoryControl,
		domain.AuditActionSaveRole:           domain.AuditCategoryControl,
		domain.AuditActionSetPrincipalAccess: domain.AuditCategoryControl,
		domain.AuditActionSetPrincipalState:  domain.AuditCategoryControl,
		domain.AuditActionRemovePrincipal:    domain.AuditCategoryControl,
	}
	for _, action := range domain.AllAuditActions() {
		want := domain.AuditCategoryControl
		if category, ok := categories[action]; ok {
			want = category
		}
		if got := action.Category(); got != want {
			t.Errorf("Category(%q) = %q, want %q", action, got, want)
		}
	}
}

func TestAuditActionsByCategory_PartitionsCatalogue(t *testing.T) {
	t.Parallel()
	all := domain.AllAuditActions()
	control := domain.AuditActionsByCategory(domain.AuditCategoryControl)
	trading := domain.AuditActionsByCategory(domain.AuditCategoryTrading)

	if len(control)+len(trading) != len(all) {
		t.Fatalf("partition sizes %d+%d != %d", len(control), len(trading), len(all))
	}
	if len(trading) != 3 {
		t.Fatalf("trading category = %d actions, want 3: %+v", len(trading), trading)
	}
	seen := make(map[domain.AuditAction]int, len(all))
	for _, action := range append(append([]domain.AuditAction{}, control...), trading...) {
		seen[action]++
	}
	for _, action := range all {
		if seen[action] != 1 {
			t.Errorf("action %q appears %d times across categories, want 1", action, seen[action])
		}
	}
}

// TestAllAuditActionsCoversEveryConstant guards that AllAuditActions includes
// every AuditAction constant declared in domain.go. It scans the source file
// for lines of the form `AuditActionXxx AuditAction = "literal"` and verifies
// each literal appears in the AllAuditActions slice.
func TestAllAuditActionsCoversEveryConstant(t *testing.T) {
	t.Parallel()

	src, err := os.ReadFile("domain.go")
	if err != nil {
		t.Fatalf("read domain.go: %v", err)
	}

	// Matches: AuditActionXxx  AuditAction = "literal"
	re := regexp.MustCompile(`AuditAction\w+\s+AuditAction\s*=\s*"([^"]+)"`)
	matches := re.FindAllSubmatch(src, -1)
	if len(matches) < 10 {
		t.Fatalf("regexp found only %d AuditAction constants - check the pattern", len(matches))
	}

	inSlice := make(map[string]struct{}, len(domain.AllAuditActions()))
	for _, action := range domain.AllAuditActions() {
		inSlice[string(action)] = struct{}{}
	}

	for _, m := range matches {
		literal := strings.TrimSpace(string(m[1]))
		if _, ok := inSlice[literal]; !ok {
			t.Errorf("audit action %q is declared but missing from AllAuditActions()", literal)
		}
	}
}

// --- ValidateMarketDataMark ---

func TestValidateMarketDataMark(t *testing.T) {
	t.Parallel()

	// The mark maps to the engine Quote mark, a signed Option<Price>, so sign and
	// zero are accepted; only decimal syntax is enforced here. An empty string
	// means "no manual price".
	ok := []string{"", "0", "-1.5", "-0", "42", "0.0001", "100.25"}
	for _, mark := range ok {
		t.Run("ok/"+mark, func(t *testing.T) {
			t.Parallel()
			if err := domain.ValidateMarketDataMark(mark); err != nil {
				t.Fatalf("mark %q: unexpected error: %v", mark, err)
			}
		})
	}

	bad := []string{"abc", "NaN", "Inf", "1.2.3", "--1"}
	for _, mark := range bad {
		t.Run("err/"+mark, func(t *testing.T) {
			t.Parallel()
			if err := domain.ValidateMarketDataMark(mark); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("mark %q: expected ErrInvalid, got %v", mark, err)
			}
		})
	}
}

// --- ParseEngineDecimal ---

func FuzzParseEngineDecimal(f *testing.F) {
	for _, value := range []string{
		"1e3", "1E-2", "0e2147483648", "-0e3", "5.e1", "1_0e3", "e5",
		"+5", ".5", "5.", "-0.00", "0005", "100.50", "1_000", "1__2",
		"1_.2", ".5_", "1._2", "", "abc", strings.Repeat("e", 65),
	} {
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value string) {
		got, err := domain.ParseEngineDecimal(value)
		switch {
		case utf8.RuneCountInString(value) > 64:
			if !errors.Is(err, domain.ErrInvalid) || strings.Contains(err.Error(), value) {
				t.Fatalf("oversized decimal = %v, want refusal without echo", err)
			}
		case strings.ContainsAny(value, "eE"):
			if !errors.Is(err, domain.ErrInvalid) || !errors.Is(err, param.ErrInvalidFormat) {
				t.Fatalf("exponent %q = %v, want ErrInvalid and ErrInvalidFormat", value, err)
			}
		default:
			want, sdkErr := param.NewPnlFromString(value)
			if (err == nil) != (sdkErr == nil) || err == nil && !got.Equal(want.Decimal()) {
				t.Fatalf("decimal %q = %v, %v, SDK = %v, %v", value, got, err, want, sdkErr)
			}
		}
	})
}

func TestSDKRejectsLeadingFractionSeparator(t *testing.T) {
	const value = "1._2"
	if err := domain.ValidateDecimalText(value); err != nil {
		t.Fatalf("Officer precheck: %v", err)
	}
	if _, err := domain.ParseEngineDecimal(value); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("SDK fractional separator = %v, want refusal", err)
	}
}

func TestParseEngineDecimal(t *testing.T) {
	t.Parallel()

	const largest = "79228162514264337593543950335" // 2^96 - 1
	ok := []struct {
		value string
		want  string
	}{
		{"0", "0"}, {"-0", "0"}, {"0.000", "0"},
		{"+5", "5"}, {".5", "0.5"}, {"5.", "5"}, {"-0.00", "0"}, {"0005", "5"},
		{"1_000", "1000"}, {"1__2", "12"}, {"1_.2", "1.2"}, {".5_", "0.5"},
		{"42", "42"}, {"+42", "42"}, {"-1.5", "-1.5"}, {"100.50", "100.5"},
		{largest, largest}, {"-" + largest, "-" + largest},
		{"7.9228162514264337593543950335", "7.9228162514264337593543950335"},
		{"0.0000000000000000000000000001", "0.0000000000000000000000000001"},
		{strings.Repeat("0", 63) + "1", "1"},
	}
	for _, tc := range ok {
		t.Run("ok/"+tc.value, func(t *testing.T) {
			t.Parallel()
			got, err := domain.ParseEngineDecimal(tc.value)
			if err != nil {
				t.Fatalf("ParseEngineDecimal(%q): unexpected error: %v", tc.value, err)
			}
			// The exponent comes first: printing a decimal at a huge exponent
			// would itself build the number this function must never build.
			if got.String() != tc.want {
				t.Fatalf("ParseEngineDecimal(%q) = %s, want %s", tc.value, got, tc.want)
			}
		})
	}

	// The length limit counts characters, so 64 two-byte runes reach the parse.
	sdkRejected := []string{
		"", "abc", "1.2.3", "1,5", "NaN", "Inf", "--1", strings.Repeat("é", 64),
		largest + ".0", "0." + strings.Repeat("0", 29),
		"0.00000000000000000000000000010",
		"79228162514264337593543950336",
		"-79228162514264337593543950336",
		"7.9228162514264337593543950336",
		"0.00000000000000000000000000001",
		"0.00000000000000000000000000011",
	}
	checkRefusal := func(value string, reason error) {
		t.Run("invalid/"+value, func(t *testing.T) {
			t.Parallel()
			_, err := domain.ParseEngineDecimal(value)
			want := fmt.Sprintf("%q is not a valid decimal: %v: invalid", value, reason)
			if !errors.Is(err, domain.ErrInvalid) || err.Error() != want {
				t.Fatalf("ParseEngineDecimal(%q) = %v, want %q wrapping ErrInvalid", value, err, want)
			}
		})
	}
	for _, value := range sdkRejected {
		_, reason := param.NewPnlFromString(value)
		checkRefusal(value, reason)
	}
	for _, value := range []string{
		"1e", "1.5e-2147483648", "1e28", "0e28", "-1e-2", "0e-93", "0e2147483647",
		"16e-29", "100e-31", "1e29", "8e28", "1e2147483647", "1e-2147483648",
	} {
		checkRefusal(value, param.ErrInvalidFormat)
	}

	// The length is checked before the parse, and its error does not repeat
	// the value: the value 1 and a non-decimal, each written in 65 characters.
	tooLong := []string{"1." + strings.Repeat("0", 63), strings.Repeat("x", 65)}
	for _, value := range tooLong {
		t.Run("too-long/"+value, func(t *testing.T) {
			t.Parallel()
			_, err := domain.ParseEngineDecimal(value)
			const want = "65 code points, at most 64: invalid"
			if !errors.Is(err, domain.ErrInvalid) || err.Error() != want {
				t.Fatalf("ParseEngineDecimal(%q) = %v, want %q wrapping ErrInvalid", value, err, want)
			}
		})
	}
}

// requireWithinASecond runs call and fails t unless it returns within a
// second, so a call whose work grows with a value's exponent fails after it
// returns. A call that never returns is left to go test's -timeout. what names
// the call in that failure.
func requireWithinASecond(t *testing.T, what string, call func()) {
	t.Helper()
	start := time.Now()
	call()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("%s took %v, want under a second", what, elapsed)
	}
}

// TestParseEngineDecimalIsBoundedByLength proves the work never follows the
// exponent, and that a value past the length limit is refused before it is
// parsed: each value must be refused well inside the time budget, where
// building ten to the exponent, or dropping the zeros of a long value one by
// one, would take far longer.
func TestParseEngineDecimalIsBoundedByLength(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		value string
	}{
		{"largest-exponent", "1e2147483647"},
		{"smallest-exponent", "1e-2147483648"},
		{"zero-at-largest-exponent", "0e2147483647"},
		// The value 1, written in 500,009 characters.
		{"long-in-range-value", "1" + strings.Repeat("0", 500000) + "e-500000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var err error
			requireWithinASecond(t, fmt.Sprintf("ParseEngineDecimal(%.24q)", tc.value), func() {
				_, err = domain.ParseEngineDecimal(tc.value)
			})
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("ParseEngineDecimal(%.24q) error = %v, want one wrapping ErrInvalid", tc.value, err)
			}
		})
	}
}

func TestDestinationSentinels(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err     error
		message string
	}{
		{domain.ErrDestinationAmbiguous, "several destinations; name one"},
		{domain.ErrNoDestination, "no destination for the account in this mode"},
	} {
		if tc.err.Error() != tc.message || !domain.IsSentinel(tc.err) {
			t.Errorf("destination sentinel = %v, want registered %q", tc.err, tc.message)
		}
	}
}

func TestLimitWriteValidate(t *testing.T) {
	t.Parallel()
	for _, write := range []domain.LimitWrite{
		domain.LimitWriteAdd, domain.LimitWriteChange, domain.LimitWriteReplace,
	} {
		if err := write.Validate(); err != nil {
			t.Errorf("intent %q: %v", write, err)
		}
	}
	for _, write := range []domain.LimitWrite{"", "unknown"} {
		err := write.Validate()
		want := fmt.Sprintf("unknown limit write intent %q: %s", write, domain.ErrInvalid)
		if !errors.Is(err, domain.ErrInvalid) || err.Error() != want {
			t.Errorf("intent %q error = %v, want %q", write, err, want)
		}
	}
}

func TestEveryDomainSentinelIsRegistered(t *testing.T) {
	t.Parallel()

	sentinels := map[string]error{
		"ErrAccountMissing":             domain.ErrAccountMissing,
		"ErrAccountsNotManaged":         domain.ErrAccountsNotManaged,
		"ErrApprovalRequired":           domain.ErrApprovalRequired,
		"ErrAssetMissing":               domain.ErrAssetMissing,
		"ErrAuditIdentityUnavailable":   domain.ErrAuditIdentityUnavailable,
		"ErrAlreadyExists":              domain.ErrAlreadyExists,
		"ErrConflict":                   domain.ErrConflict,
		"ErrCurrencyValuedLimit":        domain.ErrCurrencyValuedLimit,
		"ErrCurrentPasswordInvalid":     domain.ErrCurrentPasswordInvalid,
		"ErrDestinationAmbiguous":       domain.ErrDestinationAmbiguous,
		"ErrEngineRestarting":           domain.ErrEngineRestarting,
		"ErrExecutionReportRequired":    domain.ErrExecutionReportRequired,
		"ErrFeeAccountRequired":         domain.ErrFeeAccountRequired,
		"ErrForbidden":                  domain.ErrForbidden,
		"ErrHasDependents":              domain.ErrHasDependents,
		"ErrHostNotAllowed":             domain.ErrHostNotAllowed,
		"ErrInvalid":                    domain.ErrInvalid,
		"ErrInvalidPassword":            domain.ErrInvalidPassword,
		"ErrInvalidRecoveryCode":        domain.ErrInvalidRecoveryCode,
		"ErrLoosening":                  domain.ErrLoosening,
		"ErrLimitExists":                domain.ErrLimitExists,
		"ErrMarketDataNotConfigured":    domain.ErrMarketDataNotConfigured,
		"ErrNoChange":                   domain.ErrNoChange,
		"ErrNoDestination":              domain.ErrNoDestination,
		"ErrNonReleaseArchive":          domain.ErrNonReleaseArchive,
		"ErrNonReleaseConfirmation":     domain.ErrNonReleaseConfirmation,
		"ErrNotFound":                   domain.ErrNotFound,
		"ErrNotImplemented":             domain.ErrNotImplemented,
		"ErrOriginNotAllowed":           domain.ErrOriginNotAllowed,
		"ErrPnlBoundCurrencyMismatch":   domain.ErrPnlBoundCurrencyMismatch,
		"ErrReservedGroup":              domain.ErrReservedGroup,
		"ErrSetupComplete":              domain.ErrSetupComplete,
		"ErrSetupRequired":              domain.ErrSetupRequired,
		"ErrTerminalOrder":              domain.ErrTerminalOrder,
		"ErrTooLarge":                   domain.ErrTooLarge,
		"ErrTooManyAttempts":            domain.ErrTooManyAttempts,
		"ErrTradingMappingPending":      domain.ErrTradingMappingPending,
		"ErrTradingModeMismatch":        domain.ErrTradingModeMismatch,
		"ErrTradingProviderUnavailable": domain.ErrTradingProviderUnavailable,
		"ErrTradingAccessNotification":  domain.ErrTradingAccessNotification,
		"ErrExecutionPolicyUnsupported": domain.ErrExecutionPolicyUnsupported,
		"ErrUnauthorized":               domain.ErrUnauthorized,
		"ErrUnsupportedMediaType":       domain.ErrUnsupportedMediaType,
		"ErrUpstream":                   domain.ErrUpstream,
		"ErrVenueOrderManaged":          domain.ErrVenueOrderManaged,
		"ErrWrongToken":                 domain.ErrWrongToken,
	}
	declared := exportedDomainErrorVariableNames(t)
	registered := make([]string, 0, len(sentinels))
	for name := range sentinels {
		registered = append(registered, name)
	}
	sort.Strings(registered)
	if strings.Join(declared, "\x00") != strings.Join(registered, "\x00") {
		t.Fatalf(
			"exported domain Err variables = %v, runtime sentinel table = %v",
			declared,
			registered,
		)
	}
	for _, name := range registered {
		if !domain.IsSentinel(sentinels[name]) {
			t.Errorf("domain.%s is not registered as a sentinel", name)
		}
	}
}

func exportedDomainErrorVariableNames(t *testing.T) []string {
	t.Helper()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read domain package directory: %v", err)
	}
	fileSet := token.NewFileSet()
	var sourceFiles []*ast.File
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() ||
			!strings.HasSuffix(name, ".go") ||
			strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(
			fileSet,
			name,
			nil,
			parser.SkipObjectResolution,
		)
		if err != nil {
			t.Fatalf("parse domain source %q: %v", name, err)
		}
		if file.Name.Name == "domain" {
			sourceFiles = append(sourceFiles, file)
		}
	}
	if len(sourceFiles) == 0 {
		t.Fatal("parse domain package: package domain is missing")
	}

	var names []string
	for _, file := range sourceFiles {
		for _, declaration := range file.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.VAR {
				continue
			}
			for _, specification := range general.Specs {
				values, ok := specification.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, name := range values.Names {
					if ast.IsExported(name.Name) &&
						strings.HasPrefix(name.Name, "Err") {
						names = append(names, name.Name)
					}
				}
			}
		}
	}
	sort.Strings(names)
	return names
}

// TestWithValidationPointerRelabelsWrappedError keeps validation details while
// replacing the pointer through an error wrapper.
func TestWithValidationPointerRelabelsWrappedError(t *testing.T) {
	t.Parallel()

	original := domain.ValidateAccountID("")
	wrapped := fmt.Errorf("validate create request: %w", original)
	got := domain.WithValidationPointer("/code", wrapped)
	if pointer := domain.ValidationPointer(got); pointer != "/code" {
		t.Errorf("pointer = %q, want %q", pointer, "/code")
	}
	if constraint := domain.ValidationConstraint(got); constraint != "required" {
		t.Errorf("constraint = %q, want %q", constraint, "required")
	}
	if !errors.Is(got, domain.ErrInvalid) {
		t.Errorf("error = %v, want ErrInvalid", got)
	}
	if got.Error() != wrapped.Error() {
		t.Errorf("message = %q, want %q", got, wrapped)
	}

	nonValidation := errors.New("not a validation error")
	if got := domain.WithValidationPointer("/code", nonValidation); got != nonValidation {
		t.Errorf("non-validation error = %v, want unchanged %v", got, nonValidation)
	}
}

// TestAssetMissingErrorMatching covers the sentinel contract: the typed error
// matches ErrAssetMissing, carries the offending code, and is deliberately not
// an ErrNotFound so the surface can emit a distinct error code.
func TestAssetMissingErrorMatching(t *testing.T) {
	t.Parallel()

	err := fmt.Errorf("upsert trading instrument: %w", domain.NewAssetMissingError("USDT"))
	if !errors.Is(err, domain.ErrAssetMissing) {
		t.Fatalf("error = %v, want ErrAssetMissing", err)
	}
	if errors.Is(err, domain.ErrNotFound) {
		t.Fatal("ErrAssetMissing must not match ErrNotFound")
	}
	var typed domain.AssetMissingError
	if !errors.As(err, &typed) {
		t.Fatalf("error %v does not carry AssetMissingError", err)
	}
	if typed.Asset != "USDT" {
		t.Fatalf("carried asset = %q, want USDT", typed.Asset)
	}
	if !strings.Contains(err.Error(), `"USDT"`) {
		t.Fatalf("message %q does not name the asset", err)
	}
}

func TestDecimalErrorSource(t *testing.T) {
	good := domain.LimitPosition{MaxPosition: "1"}
	bad := domain.LimitPosition{MaxPosition: "1e3"}
	if err := bad.NoLooserThan(good); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("new bound = %v, want invalid", err)
	}
	if err := good.NoLooserThan(bad); err == nil || errors.Is(err, domain.ErrInvalid) {
		t.Errorf("stored bound = %v, want internal", err)
	}
	reason := param.ErrInvalidFormat
	_, open := domain.ParseOpenQuantity("1e3")
	_, decimalErr := domain.ParseEngineDecimal("1e3")
	if open == nil || open.Error() != decimalErr.Error() {
		t.Errorf("open = %v, want %v", open, decimalErr)
	}
	_, base := domain.AddDecimals("1e3", "")
	_, delta := domain.AddDecimals("", "1e3")
	for name, err := range map[string]error{"open": open, "base": base, "delta": delta, "quantity": orderSize("1e3", "").Validate()} {
		if err == nil || !strings.Contains(err.Error(), reason.Error()) || errors.Is(err, domain.ErrInvalid) != (name != "open") {
			t.Errorf("%s = %v, want decimal reason %v and source class", name, err, reason)
		}
	}
}

func TestOversizedManualPriceWithSpace(t *testing.T) {
	price := " " + strings.Repeat("0", 63) + "1"
	err := domain.ValidateMarketDataInstrument(domain.MarketDataInstrument{
		Instance:       "manual",
		ExternalSymbol: "AAPL",
		BaseAsset:      "AAPL",
		QuoteAsset:     "USD",
		ManualPrice:    price,
	})
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "at most 64") || strings.Contains(err.Error(), price) {
		t.Errorf("oversized manual price = %v", err)
	}
}

func TestReportLengthsBeforeRegistration(t *testing.T) {
	for _, size := range []int{64, 65} {
		value := strings.Repeat("0", size-1) + "1"
		for name, in := range map[string]domain.ExecutionReportInput{
			"commission": {OrderStatus: domain.OrderStatusCancelled, Commission: &domain.Commission{Currency: "USD", Amount: value}},
			"leaves":     {OrderStatus: domain.OrderStatusPartiallyFilled, FillQuantity: "1", FillPrice: "1", LeavesQuantity: value},
			"fill":       {OrderStatus: domain.OrderStatusFilled, FillQuantity: value, FillPrice: "1", LeavesQuantity: "0"},
			"price":      {OrderStatus: domain.OrderStatusFilled, FillQuantity: "1", FillPrice: value, LeavesQuantity: "0"},
		} {
			_, err := domain.ExecutionReportRequiresEngine(in)
			if size == 64 && err != nil || size == 65 && (!errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "at most 64") || strings.Contains(err.Error(), value)) {
				t.Errorf("%s length %d = %v", name, size, err)
			}
		}
	}
}

func TestValidateShortProceeds(t *testing.T) {
	for _, entries := range [][]domain.ShortProceeds{
		{},
		{{Currency: "USD", Amount: "1"}, {Currency: "EUR", Amount: "2"}},
	} {
		if err := domain.ValidateShortProceeds(entries); err != nil {
			t.Errorf("valid snapshot %+v: %v", entries, err)
		}
	}
	for _, entries := range [][]domain.ShortProceeds{
		{{Amount: "1"}},
		{{Currency: "USD", Amount: "1"}, {Currency: "USD", Amount: "2"}},
		{{Currency: "USD", Amount: "0"}},
		{{Currency: "USD", Amount: "-1"}},
		{{Currency: "USD", Amount: "bad"}},
	} {
		if err := domain.ValidateShortProceeds(entries); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("snapshot %+v: got %v, want invalid", entries, err)
		}
	}
}

func TestValidateProceedsChanges(t *testing.T) {
	leg := func(currency, delta, absolute string) domain.BalanceSettlement {
		return domain.BalanceSettlement{Asset: "AAPL", Outcome: domain.AdjustmentOutcomeAccepted{
			ShortProceeds: []domain.ShortProceedsOutcome{{Currency: currency, Delta: delta, Absolute: absolute}},
		}}
	}
	multi := leg("USD", "-1", "0")
	multi.Outcome.ShortProceeds = append(multi.Outcome.ShortProceeds,
		domain.ShortProceedsOutcome{Currency: "EUR", Delta: "0", Absolute: "2"})
	other := leg("USD", "1", "1")
	other.Asset = "MSFT"
	for _, changes := range [][]domain.BalanceSettlement{
		{},
		{multi},
		{leg("USD", "-1", "2")},
		{leg("USD", "0", "1")},
		{leg("USD", "-1", "0")},
		{leg("USD", "1", "1"), other},
	} {
		if err := domain.ValidateProceedsChanges(changes); err != nil {
			t.Errorf("valid changes %+v: %v", changes, err)
		}
	}
	multi.Outcome.ShortProceeds[1].Currency = "USD"
	for _, changes := range [][]domain.BalanceSettlement{
		{multi},
		{leg("", "1", "1")},
		{leg("USD", "1", "1"), leg("USD", "-1", "0")},
		{leg("USD", "-2", "-1")},
		{leg("USD", "bad", "1")},
		{leg("USD", "1", "bad")},
	} {
		if err := domain.ValidateProceedsChanges(changes); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("changes %+v: got %v, want invalid", changes, err)
		}
	}
}

func TestAdjustmentAgentFields(t *testing.T) {
	decisions := map[string]string{
		"Asset": "account currency", "Type": "reason",
		"Balance": "lower", "Held": "lower", "Incoming": "lower",
		"BalanceBounds": "constraint", "HeldBounds": "constraint", "IncomingBounds": "constraint",
		"AverageEntryPrice": "unchanged", "RealizedPnl": "unchanged", "RealizedPnlHaltReason": "internal",
		"ShortProceeds": "refuse",
	}
	for _, f := range reflect.VisibleFields(reflect.TypeOf(domain.AdjustmentRequest{})) {
		if f.IsExported() && decisions[f.Name] == "" {
			t.Errorf("no agent decision for %s", f.Name)
		}
	}
	current := domain.Balance{Available: "-5", Held: "0", Incoming: "0", ShortProceeds: []domain.ShortProceeds{{Currency: "EUR", Amount: "10"}}}
	for _, tc := range []struct{ currency, mode, value string }{
		{"GBP", "absolute", "1"}, {"EUR", "delta", "1"}, {"EUR", "delta", "-1"}, {"EUR", "absolute", "0"}, {"EUR", "delta", "0"}, {"EUR", "absolute", "10"},
	} {
		r := domain.AdjustmentRequest{Asset: "USD", ShortProceeds: &domain.ShortProceedsAdjustment{Currency: tc.currency, Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentAmountMode(tc.mode), Value: tc.value}}}
		for _, b := range []*domain.AdjustmentAmount{nil, {Mode: domain.AdjustmentModeDelta, Value: "-1"}} {
			r.Balance = b
			if err := r.NoLooserThan("USD", current); !errors.Is(err, domain.ErrLoosening) {
				t.Fatalf("agent proceeds %+v: %v", tc, err)
			}
		}
	}
}

func TestAdjustmentProceedsDecimalParity(t *testing.T) {
	for _, v := range []string{"", "-0", "0", "+5", "-5.0", ".5", "5.", "1_000", "abc", " 1", "1e5", "1.00000000000000000000000000001", strings.Repeat("9", 65)} {
		_, sdkErr := param.NewPositionSizeFromString(v)
		_, err := domain.ParseEngineDecimal(v)
		if (err == nil) != (sdkErr == nil && domain.ValidateDecimalText(v) == nil) {
			t.Errorf("decimal %q: domain %v SDK %v", v, err, sdkErr)
		}
	}
}

func TestAverageDropped(t *testing.T) {
	for _, tc := range []struct {
		name     string
		out      domain.AdjustmentOutcomeAccepted
		reported bool
		want     bool
	}{
		{"reserved", domain.AdjustmentOutcomeAccepted{
			BalanceDelta: "-3.3333333333333333333333333333", HeldDelta: "3.3333333333333333333333333333",
		}, false, false},
		{"released", domain.AdjustmentOutcomeAccepted{BalanceDelta: "2", HeldDelta: "-2.0"}, false, false},
		{"expected more", domain.AdjustmentOutcomeAccepted{IncomingDelta: "2"}, false, false},
		{"took a fee into its P&L", domain.AdjustmentOutcomeAccepted{RealizedPnlDelta: "-1", RealizedPnlResult: "-1"}, false, false},
		{"filled from held", domain.AdjustmentOutcomeAccepted{HeldDelta: "-2"}, false, true},
		{"filled at a price", domain.AdjustmentOutcomeAccepted{BalanceDelta: "2", AverageEntryPrice: "50"}, true, false},
		// A fee in the bought asset takes back all of it.
		{"bought for its fee", domain.AdjustmentOutcomeAccepted{IncomingDelta: "-1"}, true, true},
	} {
		got, err := domain.BalanceSettlement{Outcome: tc.out, AverageReported: tc.reported}.AverageDropped()
		if err != nil || got != tc.want {
			t.Errorf("%s: %v %v, want %v", tc.name, got, err, tc.want)
		}
	}
	for _, out := range []domain.AdjustmentOutcomeAccepted{{BalanceDelta: "bad"}, {HeldDelta: "bad"}} {
		if _, err := (domain.BalanceSettlement{Outcome: out}).AverageDropped(); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("bad delta %+v: %v", out, err)
		}
	}
}

func TestProceedsCostValidation(t *testing.T) {
	for _, tc := range []struct {
		name, mode, amount, cost string
		valid                    bool
	}{
		{"absolute zero", "absolute", "0", "1", false},
		{"absolute scaled zero", "absolute", "0.00", "0", false},
		{"absolute signed zero", "absolute", "-0", "-1", false},
		{"malformed", "delta", "0", "oops", false},
		{"exponent", "delta", "0", "1e2", false},
		{"overflow", "delta", "0", "79228162514264337593543950336", false},
		{"delta zero", "delta", "0", "0", true},
		{"negative cost", "absolute", "2", "-1", true},
		{"unknown", "absolute", "0", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req domain.AdjustmentRequest
			wire := `{"asset":"AAPL","short_proceeds":{"currency":"EUR","amount":{"mode":"` + tc.mode + `","value":"` + tc.amount + `"},"cost_basis":"` + tc.cost + `"}}`
			if err := json.Unmarshal([]byte(wire), &req); err != nil {
				t.Fatal(err)
			}
			err := req.ValidateProceeds()
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v error=%v", tc.valid, err)
			}
			if !tc.valid && domain.ValidationPointer(err) != "/shortProceeds/costBasis" {
				t.Fatalf("pointer=%q", domain.ValidationPointer(err))
			}
		})
	}
}
