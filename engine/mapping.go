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

package engine

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"go.openpit.dev/openpit/accountadjustment"
	"go.openpit.dev/openpit/configure"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pkg/optional"
	"go.openpit.dev/openpit/pretrade"
	"go.openpit.dev/openpit/pretrade/policies"
	"go.openpit.dev/openpit/reject"

	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/internal/adjustoutcome"
)

// --- engine-id resolution ---------------------------------------------------

// idResolver maps domain dictionary aliases onto stored integer engine ids.
// Copies share one state so passing a resolver through mapping helpers never
// copies its mutex. Aliases can be published or renamed while hot-path lookups
// continue; numeric ids remain stable and are never derived by hashing aliases.
type idResolver struct {
	shared *idResolverState
}

type idResolverState struct {
	mu sync.RWMutex

	accounts       map[domain.AccountID]param.AccountID
	accountAliases map[uint64]domain.AccountID
	// Resolver asset ids are copied with Safe; Unsafe borrows finalizer-backed
	// C memory and must not back resolver comparisons or map keys.
	assets       map[string]param.Asset
	assetIDs     map[domain.EngineAssetID]param.Asset
	assetAliases map[string]string
	groups       map[string]param.AccountGroupID
	groupAliases map[uint32]string
}

// newIDResolver builds the resolver from the snapshot's complete dictionary,
// converting persisted account and group ids with the binding's integer
// constructors and constructing each asset once from its decimal engine id. An
// unassigned or out-of-range persisted id is corruption of our own dictionary
// and aborts the build.
func newIDResolver(
	accounts []domain.Account,
	groups []domain.AccountGroup,
	assets []domain.Asset,
) (idResolver, error) {
	r := newEmptyIDResolver(len(accounts), len(groups), len(assets))
	for _, account := range accounts {
		if err := r.addAccountResolverEntry(account); err != nil {
			return idResolver{}, err
		}
	}
	for _, group := range groups {
		if err := r.addGroupResolverEntry(group); err != nil {
			return idResolver{}, err
		}
	}
	for _, asset := range assets {
		if err := r.addAssetResolverEntry(asset); err != nil {
			return idResolver{}, err
		}
	}
	return r, nil
}

func newEmptyIDResolver(accountCount, groupCount, assetCount int) idResolver {
	return idResolver{shared: &idResolverState{
		accounts:       make(map[domain.AccountID]param.AccountID, accountCount),
		accountAliases: make(map[uint64]domain.AccountID, accountCount),
		assets:         make(map[string]param.Asset, assetCount),
		assetIDs:       make(map[domain.EngineAssetID]param.Asset, assetCount),
		assetAliases:   make(map[string]string, assetCount),
		groups:         make(map[string]param.AccountGroupID, groupCount),
		groupAliases:   make(map[uint32]string, groupCount),
	}}
}

func (r *idResolver) ensureInitialized() {
	if r.shared == nil {
		*r = newEmptyIDResolver(0, 0, 0)
	}
}

// account resolves an account code to its engine account id. An unknown request
// code (e.g. an order for an account the live engine does not run) wraps
// domain.ErrInvalid. Stored-state callers must mask that error with
// domain.Internal.
func (r idResolver) account(code domain.AccountID) (param.AccountID, error) {
	if r.shared == nil {
		return param.AccountID{}, unknownAccountAliasError(code)
	}
	r.shared.mu.RLock()
	id, ok := r.shared.accounts[code]
	r.shared.mu.RUnlock()
	if !ok {
		return param.AccountID{}, unknownAccountAliasError(code)
	}
	return id, nil
}

func (r idResolver) accountAlias(id param.AccountID) (domain.AccountID, error) {
	if r.shared == nil {
		return "", unknownAccountIDError(id)
	}
	r.shared.mu.RLock()
	code, ok := r.shared.accountAliases[uint64(id.Handle())]
	r.shared.mu.RUnlock()
	if !ok {
		return "", unknownAccountIDError(id)
	}
	return code, nil
}

// asset resolves a human asset code to the adapter's immutable ready asset.
// Request codes wrap domain.ErrInvalid; stored-state callers must mask it.
func (r idResolver) asset(code string) (param.Asset, error) {
	if r.shared == nil {
		return param.Asset{}, unknownAssetAliasError(code)
	}
	r.shared.mu.RLock()
	asset, ok := r.shared.assets[code]
	r.shared.mu.RUnlock()
	if !ok {
		return param.Asset{}, unknownAssetAliasError(code)
	}
	return asset, nil
}

// assetByID resolves an immutable asset id to the ready asset constructed when
// the dictionary was published. Quote routing uses it to avoid any code lookup
// on the hot path.
func (r idResolver) assetByID(id domain.EngineAssetID) (param.Asset, error) {
	if r.shared == nil {
		return param.Asset{}, unknownAssetIDError(id)
	}
	r.shared.mu.RLock()
	asset, ok := r.shared.assetIDs[id]
	r.shared.mu.RUnlock()
	if !ok {
		return param.Asset{}, unknownAssetIDError(id)
	}
	return asset, nil
}

// assetAlias translates an asset returned by the engine back to its human code.
// A missing entry is our corrupt published dictionary, not caller input.
func (r idResolver) assetAlias(asset param.Asset) (string, error) {
	if r.shared == nil {
		return "", unknownAssetReadyIDError(asset)
	}
	r.shared.mu.RLock()
	code, ok := r.shared.assetAliases[asset.Safe()]
	r.shared.mu.RUnlock()
	if !ok {
		return "", unknownAssetReadyIDError(asset)
	}
	return code, nil
}

// engineAssetText matches an asset named in engine reject or block text. The
// engine knows an asset only by the decimal engine id Officer registered it
// under, and its wording names one after "asset" or "currency": "asset 2:
// available 0", "for asset 2", "settlement asset 2", "barrier currency 2".
var engineAssetText = regexp.MustCompile(`\b(?:asset|currency) ([0-9]+)\b`)

// adjustmentAssetText adds the SDK's "proceeds in <id>" for adjustment
// reject details only. Blocks use engineAssetText because an operator
// may write "awaiting proceeds in 2 days".
var adjustmentAssetText = regexp.MustCompile(`\b(?:asset|currency|proceeds in) ([0-9]+)\b`)

// assetCodesIn rewrites every asset that engine reject or block text names by
// its engine id to its quoted Officer code, so a reason reads `asset "USD"`
// rather than "asset 2". The quotes delimit a code that may hold any printable
// character, and they keep the rewrite from matching again: a persisted block
// is restored into the engine with the rewritten text, the engine re-emits it
// as a reject, and a numeric code such as "99" must not be read as engine id 99.
// An id without a published code means the resolver and the engine disagree
// about the dictionary, so the text is refused rather than passed on with the
// engine id left in it.
func (r idResolver) assetCodesIn(text string) (string, error) {
	return r.assetCodesMatching(text, engineAssetText)
}

func (r idResolver) assetCodesMatching(text string, pattern *regexp.Regexp) (string, error) {
	matches := pattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text, nil
	}
	if r.shared == nil {
		return "", fmt.Errorf("engine: asset resolver is not initialized")
	}
	r.shared.mu.RLock()
	defer r.shared.mu.RUnlock()
	var out strings.Builder
	end := 0
	for _, match := range matches {
		idStart, idEnd := match[2], match[3]
		code, ok := r.shared.assetAliases[text[idStart:idEnd]]
		if !ok {
			return "", fmt.Errorf(
				"engine: engine text %q names unknown asset engine id %s",
				text, text[idStart:idEnd],
			)
		}
		out.WriteString(text[end:idStart])
		out.WriteString(strconv.Quote(code))
		end = idEnd
	}
	out.WriteString(text[end:])
	return out.String(), nil
}

// group resolves a group code to its engine group id. Unknown request codes
// wrap domain.ErrInvalid; stored-state callers must mask it.
func (r idResolver) group(code string) (param.AccountGroupID, error) {
	if r.shared == nil {
		return param.AccountGroupID{}, unknownGroupAliasError(code)
	}
	r.shared.mu.RLock()
	id, ok := r.shared.groups[code]
	r.shared.mu.RUnlock()
	if !ok {
		return param.AccountGroupID{}, unknownGroupAliasError(code)
	}
	return id, nil
}

func unknownAccountAliasError(code domain.AccountID) error {
	return fmt.Errorf("engine: unknown account resolver alias %q: %w", code, domain.ErrInvalid)
}

func unknownAccountIDError(id param.AccountID) error {
	return fmt.Errorf("engine: unknown account engine id %d", id.Handle())
}

func unknownAssetAliasError(code string) error {
	return fmt.Errorf("engine: unknown asset resolver alias %q: %w", code, domain.ErrInvalid)
}

func unknownAssetIDError(id domain.EngineAssetID) error {
	return fmt.Errorf("engine: unknown asset engine id %d: %w", id, marketdata.ErrUnknownAsset)
}

func unknownAssetReadyIDError(id param.Asset) error {
	return fmt.Errorf("engine: unknown asset engine id %q", id.String())
}

func unknownGroupAliasError(code string) error {
	return fmt.Errorf("engine: unknown group resolver alias %q: %w", code, domain.ErrInvalid)
}

func (r idResolver) addAccountResolverEntry(account domain.Account) error {
	id, err := engineAccountID(account.EngineAccountID, account.Code)
	if err != nil {
		return err
	}
	if r.shared == nil {
		return fmt.Errorf("engine: account resolver is not initialized")
	}

	idKey := uint64(id.Handle())
	r.shared.mu.Lock()
	defer r.shared.mu.Unlock()
	if _, exists := r.shared.accounts[account.Code]; exists {
		return fmt.Errorf(
			"engine: account resolver alias %q already exists: %w",
			account.Code, domain.ErrAlreadyExists,
		)
	}
	if alias, exists := r.shared.accountAliases[idKey]; exists {
		return fmt.Errorf(
			"engine: account engine id %d already belongs to resolver alias %q",
			account.EngineAccountID, alias,
		)
	}
	r.shared.accounts[account.Code] = id
	r.shared.accountAliases[idKey] = account.Code
	return nil
}

func (r idResolver) addAssetResolverEntry(asset domain.Asset) error {
	ready, err := engineAsset(asset.EngineAssetID, asset.Code)
	if err != nil {
		return err
	}
	if r.shared == nil {
		return fmt.Errorf("engine: asset resolver is not initialized")
	}

	id := ready.Safe()
	r.shared.mu.Lock()
	defer r.shared.mu.Unlock()
	if _, exists := r.shared.assets[asset.Code]; exists {
		return fmt.Errorf(
			"engine: asset resolver alias %q already exists: %w",
			asset.Code, domain.ErrAlreadyExists,
		)
	}
	if alias, exists := r.shared.assetAliases[id]; exists {
		return fmt.Errorf(
			"engine: asset engine id %d already belongs to resolver alias %q",
			asset.EngineAssetID, alias,
		)
	}
	if _, exists := r.shared.assetIDs[asset.EngineAssetID]; exists {
		return fmt.Errorf(
			"engine: asset engine id %d already exists",
			asset.EngineAssetID,
		)
	}
	r.shared.assets[asset.Code] = ready
	r.shared.assetIDs[asset.EngineAssetID] = ready
	r.shared.assetAliases[id] = asset.Code
	return nil
}

func (r idResolver) renameAccountResolverEntry(
	oldCode domain.AccountID, account domain.Account,
) error {
	targetID, err := engineAccountID(account.EngineAccountID, account.Code)
	if err != nil {
		return err
	}
	if r.shared == nil {
		return domain.Internal(unknownAccountAliasError(oldCode))
	}

	r.shared.mu.Lock()
	defer r.shared.mu.Unlock()
	currentID, exists := r.shared.accounts[oldCode]
	if !exists {
		return domain.Internal(unknownAccountAliasError(oldCode))
	}
	if currentID.Handle() != targetID.Handle() {
		return fmt.Errorf(
			"engine: account resolver alias %q has engine id %s, target %q has %d",
			oldCode, currentID, account.Code, account.EngineAccountID,
		)
	}
	if oldCode == account.Code {
		return nil
	}
	if _, exists := r.shared.accounts[account.Code]; exists {
		return fmt.Errorf(
			"engine: account resolver alias %q already exists: %w",
			account.Code, domain.ErrAlreadyExists,
		)
	}

	delete(r.shared.accounts, oldCode)
	r.shared.accounts[account.Code] = currentID
	r.shared.accountAliases[uint64(currentID.Handle())] = account.Code
	return nil
}

func (r idResolver) renameAssetResolverEntry(oldCode string, asset domain.Asset) error {
	if err := domain.ValidateEngineAssetID(asset.EngineAssetID); err != nil {
		return fmt.Errorf("engine: asset %q engine id: %w", asset.Code, domain.Internal(err))
	}
	if r.shared == nil {
		return fmt.Errorf("engine: asset resolver is not initialized")
	}

	r.shared.mu.Lock()
	defer r.shared.mu.Unlock()
	current, exists := r.shared.assets[oldCode]
	if !exists {
		return domain.Internal(unknownAssetAliasError(oldCode))
	}
	id := current.Safe()
	if id != strconv.FormatUint(asset.EngineAssetID.Uint64(), 10) {
		return fmt.Errorf(
			"engine: asset resolver alias %q has engine id %q, target %q has %d",
			oldCode, id, asset.Code, asset.EngineAssetID,
		)
	}
	if oldCode == asset.Code {
		return nil
	}
	if _, exists := r.shared.assets[asset.Code]; exists {
		return fmt.Errorf(
			"engine: asset resolver alias %q already exists: %w",
			asset.Code, domain.ErrAlreadyExists,
		)
	}
	if alias, exists := r.shared.assetAliases[id]; !exists || alias != oldCode {
		return fmt.Errorf(
			"engine: asset resolver alias %q has corrupt engine id mapping",
			oldCode,
		)
	}

	delete(r.shared.assets, oldCode)
	r.shared.assets[asset.Code] = current
	r.shared.assetAliases[id] = asset.Code
	return nil
}

func (r idResolver) removeAssetResolverEntry(asset domain.Asset) error {
	if err := domain.ValidateEngineAssetID(asset.EngineAssetID); err != nil {
		return fmt.Errorf("engine: asset %q engine id: %w", asset.Code, domain.Internal(err))
	}
	if r.shared == nil {
		return fmt.Errorf("engine: asset resolver is not initialized")
	}

	expectedID := strconv.FormatUint(asset.EngineAssetID.Uint64(), 10)
	r.shared.mu.Lock()
	defer r.shared.mu.Unlock()
	current, exists := r.shared.assets[asset.Code]
	if !exists {
		return domain.Internal(unknownAssetAliasError(asset.Code))
	}
	currentID := current.Safe()
	if currentID != expectedID {
		return fmt.Errorf(
			"engine: asset resolver alias %q has engine id %q, removal target has %d",
			asset.Code, currentID, asset.EngineAssetID,
		)
	}
	if alias, exists := r.shared.assetAliases[expectedID]; !exists || alias != asset.Code {
		return fmt.Errorf(
			"engine: asset resolver alias %q has corrupt engine id mapping",
			asset.Code,
		)
	}

	delete(r.shared.assets, asset.Code)
	delete(r.shared.assetIDs, asset.EngineAssetID)
	delete(r.shared.assetAliases, expectedID)
	return nil
}

func (r idResolver) addGroupResolverEntry(group domain.AccountGroup) error {
	id, err := resolverGroupID(group)
	if err != nil {
		return err
	}
	if r.shared == nil {
		return fmt.Errorf("engine: group resolver is not initialized")
	}

	idKey := uint32(id.Handle())
	r.shared.mu.Lock()
	defer r.shared.mu.Unlock()
	if _, exists := r.shared.groups[group.Code]; exists {
		return fmt.Errorf(
			"engine: group resolver alias %q already exists: %w",
			group.Code, domain.ErrAlreadyExists,
		)
	}
	if alias, exists := r.shared.groupAliases[idKey]; exists {
		return fmt.Errorf(
			"engine: group engine id %d already belongs to resolver alias %q",
			group.EngineGroupID, alias,
		)
	}
	r.shared.groups[group.Code] = id
	r.shared.groupAliases[idKey] = group.Code
	return nil
}

func (r idResolver) renameGroupResolverEntry(
	oldCode string, group domain.AccountGroup,
) error {
	targetID, err := resolverGroupID(group)
	if err != nil {
		return err
	}
	if r.shared == nil {
		return domain.Internal(unknownGroupAliasError(oldCode))
	}

	r.shared.mu.Lock()
	defer r.shared.mu.Unlock()
	currentID, exists := r.shared.groups[oldCode]
	if !exists {
		return domain.Internal(unknownGroupAliasError(oldCode))
	}
	if currentID.Handle() != targetID.Handle() {
		return fmt.Errorf(
			"engine: group resolver alias %q has engine id %s, target %q has %d",
			oldCode, currentID, group.Code, group.EngineGroupID,
		)
	}
	if oldCode == group.Code {
		return nil
	}
	if _, exists := r.shared.groups[group.Code]; exists {
		return fmt.Errorf(
			"engine: group resolver alias %q already exists: %w",
			group.Code, domain.ErrAlreadyExists,
		)
	}

	delete(r.shared.groups, oldCode)
	r.shared.groups[group.Code] = currentID
	r.shared.groupAliases[uint32(currentID.Handle())] = group.Code
	return nil
}

func (r idResolver) removeGroupResolverEntry(group domain.AccountGroup) error {
	targetID, err := resolverGroupID(group)
	if err != nil {
		return err
	}
	if r.shared == nil {
		return domain.Internal(unknownGroupAliasError(group.Code))
	}

	r.shared.mu.Lock()
	defer r.shared.mu.Unlock()
	currentID, exists := r.shared.groups[group.Code]
	if !exists {
		return domain.Internal(unknownGroupAliasError(group.Code))
	}
	if currentID.Handle() != targetID.Handle() {
		return fmt.Errorf(
			"engine: group resolver alias %q has engine id %s, removal target has %d",
			group.Code, currentID, group.EngineGroupID,
		)
	}

	delete(r.shared.groups, group.Code)
	delete(r.shared.groupAliases, uint32(currentID.Handle()))
	return nil
}

func resolverGroupID(group domain.AccountGroup) (param.AccountGroupID, error) {
	if group.Code == "" {
		if group.EngineGroupID != 0 {
			return param.AccountGroupID{}, fmt.Errorf(
				"engine: default group engine id %d, want 0",
				group.EngineGroupID,
			)
		}
		return param.DefaultAccountGroup, nil
	}
	return engineGroupID(group.EngineGroupID, group.Code)
}

// engineAccountID converts a stored engine account id into a param.AccountID via
// the binding's uint64 constructor. A zero or out-of-range value is corruption
// of our own persisted id, not caller input, so it is an internal error.
func engineAccountID(id domain.EngineAccountID, code domain.AccountID) (param.AccountID, error) {
	if err := domain.ValidateEngineAccountID(id); err != nil {
		return param.AccountID{}, fmt.Errorf(
			"engine: account %q engine id: %w", code, domain.Internal(err))
	}
	return param.NewAccountIDFromUint64(id.Uint64()), nil
}

// engineGroupID converts a stored engine group id into a param.AccountGroupID
// via the binding's uint32 constructor. A zero or out-of-range value is
// corruption of our own persisted id, so it is an internal error.
func engineGroupID(id domain.EngineGroupID, code string) (param.AccountGroupID, error) {
	if err := domain.ValidateEngineGroupID(id); err != nil {
		return param.AccountGroupID{}, fmt.Errorf(
			"engine: group %q engine id: %w", code, domain.Internal(err))
	}
	group, err := param.NewAccountGroupIDFromUint32(id.Uint32())
	if err != nil {
		return param.AccountGroupID{}, fmt.Errorf(
			"engine: group %q engine id %d: %w", code, id.Uint32(), err)
	}
	return group, nil
}

// engineAsset converts a persisted asset surrogate into the decimal opaque
// asset string accepted by the engine. It is called only while publishing an
// entry, so the C-backed param.Asset is constructed once per asset.
func engineAsset(id domain.EngineAssetID, code string) (param.Asset, error) {
	if err := domain.ValidateEngineAssetID(id); err != nil {
		return param.Asset{}, fmt.Errorf("engine: asset %q engine id: %w", code, domain.Internal(err))
	}
	asset, err := param.NewAsset(strconv.FormatUint(id.Uint64(), 10))
	if err != nil {
		return param.Asset{}, fmt.Errorf("engine: asset %q engine id %d: %w", code, id, err)
	}
	return asset, nil
}

// --- rate-limit translation -------------------------------------------------

// rateLimitAxes maps a rate-limit barrier set onto the public Configure axes:
// broker and per-asset/account/account-asset slices are always non-nil so a
// Configure call replaces each axis wholesale (an empty slice clears the axis).
// Barriers are added and removed at runtime and a surviving key keeps its live
// counter.
func rateLimitAxes(limits []domain.LimitRate, res idResolver) (
	[]policies.RateLimitBrokerBarrier,
	[]policies.RateLimitAssetBarrier,
	[]policies.RateLimitAccountBarrier,
	[]policies.RateLimitAccountAssetBarrier,
	error,
) {
	broker := []policies.RateLimitBrokerBarrier{}
	assets := []policies.RateLimitAssetBarrier{}
	accounts := []policies.RateLimitAccountBarrier{}
	accountAssets := []policies.RateLimitAccountAssetBarrier{}
	brokerModes := make(map[reject.RuleMode]bool)

	for _, limit := range limits {
		mode, err := ruleMode(limit.Mode)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("engine: rate_limit: %w", err)
		}
		rate, err := rateLimitValue(limit)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		switch limit.Scope {
		case domain.ScopeBroker:
			// Officer stores at most one broker barrier per mode.
			if brokerModes[mode] {
				return nil, nil, nil, nil, fmt.Errorf(
					"engine: rate_limit carries more than one broker barrier for mode %q", limit.Mode)
			}
			brokerModes[mode] = true
			broker = append(broker, policies.RateLimitBrokerBarrier{Mode: mode, Limit: rate})
		case domain.ScopeAsset:
			asset, err := res.asset(limit.Asset)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			assets = append(assets, policies.RateLimitAssetBarrier{
				Mode:            mode,
				Limit:           rate,
				SettlementAsset: asset,
			})
		case domain.ScopeAccount:
			account, err := res.account(limit.Account)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			accounts = append(accounts, policies.RateLimitAccountBarrier{
				Mode:      mode,
				Limit:     rate,
				AccountID: account,
			})
		case domain.ScopeAccountAsset:
			account, err := res.account(limit.Account)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			asset, err := res.asset(limit.Asset)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			accountAssets = append(accountAssets, policies.RateLimitAccountAssetBarrier{
				Mode:            mode,
				Limit:           rate,
				AccountID:       account,
				SettlementAsset: asset,
			})
		default:
			return nil, nil, nil, nil, fmt.Errorf(
				"engine: rate_limit unsupported scope %q", limit.Scope)
		}
	}
	return broker, assets, accounts, accountAssets, nil
}

// accountAssetKey identifies (account, asset, mode) by engine ids across alias
// renames for position limits. Order-size deduplication leaves mode at zero
// because orderSizeAxes handles one single-mode instance at a time.
type accountAssetKey struct {
	account param.AccountID
	asset   string
	mode    reject.RuleMode
}

// orderSizeAxes maps an order-size barrier set onto the public Configure axes:
// an optional broker barrier and per-asset/account-asset slices. The slices are
// always non-nil so a Configure call replaces each axis wholesale (an empty
// slice clears the axis). The caller wraps broker in the explicit optional
// update shape, so nil clears the broker axis instead of leaving it unchanged.
// The at-least-one-barrier rule is enforced before this mapper runs.
func orderSizeAxes(limits []domain.LimitOrderSize, res idResolver) (
	*policies.OrderSizeBrokerBarrier,
	[]policies.OrderSizeAssetBarrier,
	[]policies.OrderSizeAccountAssetBarrier,
	error,
) {
	var broker *policies.OrderSizeBrokerBarrier
	assets := []policies.OrderSizeAssetBarrier{}
	assetIndexes := make(map[string]int)
	accountAssets := []policies.OrderSizeAccountAssetBarrier{}
	accountAssetIndexes := make(map[accountAssetKey]int)

	for _, limit := range limits {
		if err := limit.Validate(); err != nil {
			return nil, nil, nil, fmt.Errorf(
				"engine: invalid order_size_limit: %w", err,
			)
		}
		size, err := orderSizeValue(limit)
		if err != nil {
			return nil, nil, nil, err
		}
		switch limit.Scope {
		case domain.ScopeBroker:
			// The axis holds one barrier; a second one would silently replace the
			// first and lose a configured limit.
			if broker != nil {
				return nil, nil, nil, fmt.Errorf(
					"engine: order_size_limit carries more than one broker barrier")
			}
			broker = &policies.OrderSizeBrokerBarrier{Limit: size}
		case domain.ScopeUnderlyingAsset, domain.ScopeSettlementAsset:
			asset, err := res.asset(limit.Asset)
			if err != nil {
				return nil, nil, nil, err
			}
			assetKey := asset.Safe()
			if index, ok := assetIndexes[assetKey]; ok {
				merged, err := mergeOrderSizeValue(
					assets[index].Limit, size, fmt.Sprintf("asset %q", limit.Asset),
				)
				if err != nil {
					return nil, nil, nil, err
				}
				assets[index].Limit = merged
				break
			}
			assetIndexes[assetKey] = len(assets)
			assets = append(assets, policies.OrderSizeAssetBarrier{
				Limit: size,
				Asset: asset,
			})
		case domain.ScopeAccountUnderlyingAsset,
			domain.ScopeAccountSettlementAsset:
			account, err := res.account(limit.Account)
			if err != nil {
				return nil, nil, nil, err
			}
			asset, err := res.asset(limit.Asset)
			if err != nil {
				return nil, nil, nil, err
			}
			key := accountAssetKey{account: account, asset: asset.Safe()}
			if index, ok := accountAssetIndexes[key]; ok {
				merged, err := mergeOrderSizeValue(
					accountAssets[index].Limit,
					size,
					fmt.Sprintf("account %q asset %q", limit.Account, limit.Asset),
				)
				if err != nil {
					return nil, nil, nil, err
				}
				accountAssets[index].Limit = merged
				break
			}
			accountAssetIndexes[key] = len(accountAssets)
			accountAssets = append(accountAssets, policies.OrderSizeAccountAssetBarrier{
				Limit:     size,
				AccountID: account,
				Asset:     asset,
			})
		default:
			return nil, nil, nil, fmt.Errorf(
				"engine: order_size_limit unsupported scope %q", limit.Scope)
		}
	}
	return broker, assets, accountAssets, nil
}

// spotFundsPnlBoundsAxes maps the currency-valued SpotFunds P&L bounds of axis
// onto the runtime Configure tiers; bounds of other axes are skipped. Every
// returned slice is non-nil so Configure replaces all tiers wholesale.
func spotFundsPnlBoundsAxes(
	axis domain.SpotFundsPnlAxis,
	limits []domain.LimitSpotFundsPnlBounds,
	res idResolver,
) (
	[]policies.SpotFundsPnlBoundsBarrier,
	[]policies.SpotFundsPnlBoundsAccountGroupBarrier,
	[]policies.SpotFundsPnlBoundsAccountBarrier,
	error,
) {
	// A non-nil empty slice clears the global slot. Runtime configuration must
	// replace the complete stored set, not leave a removed global barrier live.
	global := []policies.SpotFundsPnlBoundsBarrier{}
	groups := []policies.SpotFundsPnlBoundsAccountGroupBarrier{}
	accounts := []policies.SpotFundsPnlBoundsAccountBarrier{}
	globalModes := make(map[reject.RuleMode]bool)

	for _, limit := range limits {
		if limit.Axis != axis {
			continue
		}
		barrier, err := spotFundsPnlBoundsBarrier(limit, res)
		if err != nil {
			return nil, nil, nil, err
		}
		switch limit.Scope {
		case domain.ScopeGlobal:
			// Officer stores at most one global barrier per axis and mode.
			if globalModes[barrier.Mode] {
				return nil, nil, nil, fmt.Errorf(
					"engine: %s carries more than one global barrier for mode %q", axis.Policy(), limit.Mode)
			}
			globalModes[barrier.Mode] = true
			global = append(global, barrier)
		case domain.ScopeAccountGroup:
			group, err := res.group(limit.AccountGroup)
			if err != nil {
				return nil, nil, nil, err
			}
			groups = append(groups, policies.SpotFundsPnlBoundsAccountGroupBarrier{
				Barrier:        barrier,
				AccountGroupID: group,
			})
		case domain.ScopeAccount:
			account, err := res.account(limit.Account)
			if err != nil {
				return nil, nil, nil, err
			}
			accounts = append(accounts, policies.SpotFundsPnlBoundsAccountBarrier{
				Barrier:   barrier,
				AccountID: account,
			})
		default:
			return nil, nil, nil, fmt.Errorf(
				"engine: %s unsupported scope %q", axis.Policy(), limit.Scope,
			)
		}
	}
	return global, groups, accounts, nil
}

// rateLimitReady maps a rate-limit barrier set onto a ready builder. Each
// domain barrier carries both max_orders and window (domain validation
// guarantees it), distributed across the broker/asset/account/account-asset
// axes by scope.
func rateLimitReady(limits []domain.LimitRate, res idResolver) (*policies.RateLimitReadyBuilder, error) {
	broker, assets, accounts, accountAssets, err := rateLimitAxes(limits, res)
	if err != nil {
		return nil, err
	}
	return policies.BuildRateLimit().PolicyGroupID(0).
		BrokerBarriers(broker...).
		AssetBarriers(assets...).
		AccountBarriers(accounts...).
		AccountAssetBarriers(accountAssets...), nil
}

type orderSizeInstance struct {
	name    string
	mode    domain.RuleMode
	sdkMode reject.RuleMode
	limits  []domain.LimitOrderSize
}

func splitOrderSizeLimits(limits []domain.LimitOrderSize) ([]orderSizeInstance, error) {
	byMode := make(map[domain.RuleMode]orderSizeInstance)
	for _, limit := range limits {
		sdkMode, err := ruleMode(limit.Mode)
		if err != nil {
			return nil, fmt.Errorf("engine: order_size_limit: %w for scope %q account %q asset %q",
				err, limit.Scope, limit.Account, limit.Asset)
		}
		instance, exists := byMode[limit.Mode]
		if !exists {
			instance = orderSizeInstance{
				name: orderSizeInstanceName(limit.Mode), mode: limit.Mode,
				sdkMode: sdkMode,
			}
		}
		instance.limits = append(instance.limits, limit)
		byMode[limit.Mode] = instance
	}
	instances := make([]orderSizeInstance, 0, len(byMode))
	for _, instance := range byMode {
		instances = append(instances, instance)
	}
	slices.SortFunc(instances, func(a, b orderSizeInstance) int {
		if a.mode == b.mode {
			return 0
		}
		if a.mode == domain.RuleModeReject {
			return -1
		}
		if b.mode == domain.RuleModeReject {
			return 1
		}
		return strings.Compare(string(a.mode), string(b.mode))
	})
	return instances, nil
}

func orderSizeInstanceName(mode domain.RuleMode) string {
	if mode == domain.RuleModeReject {
		return nameOrderSizeLimit
	}
	return nameOrderSizeLimit + "." + string(mode)
}

type orderSizeLimitKey struct {
	scope   domain.LimitScope
	account param.AccountID
	asset   string
}

type orderSizeLimitValue struct {
	maxQuantity string
	maxNotional string
}

func orderSizeLimitValues(
	limits []domain.LimitOrderSize, res idResolver,
) (map[orderSizeLimitKey]orderSizeLimitValue, error) {
	values := make(map[orderSizeLimitKey]orderSizeLimitValue, len(limits))
	for _, limit := range limits {
		key := orderSizeLimitKey{scope: limit.Scope}
		if limit.Account != "" {
			account, err := res.account(limit.Account)
			if err != nil {
				return nil, err
			}
			key.account = account
		}
		if limit.Asset != "" {
			asset, err := res.asset(limit.Asset)
			if err != nil {
				return nil, err
			}
			key.asset = asset.Safe()
		}
		values[key] = orderSizeLimitValue{
			maxQuantity: limit.MaxQuantity, maxNotional: limit.MaxNotional,
		}
	}
	return values, nil
}

// orderSizeReady maps one instance's barrier set onto a ready builder.
func orderSizeReady(limits []domain.LimitOrderSize, res idResolver) (*policies.OrderSizeLimitReadyBuilder, error) {
	builder := policies.BuildOrderSizeLimit()
	ready := builder.PolicyGroupID(0)
	broker, assets, accountAssets, err := orderSizeAxes(limits, res)
	if err != nil {
		return nil, err
	}

	if broker != nil {
		ready = ready.BrokerBarrier(*broker)
	}
	ready = ready.AssetBarriers(assets...).AccountAssetBarriers(accountAssets...)
	return ready, nil
}

// rateLimitValue extracts the engine rate limit from a typed rate barrier.
// Domain validation already bounds max_orders to (0, 1e9] and window to (0, 24h].
func rateLimitValue(limit domain.LimitRate) (policies.RateLimit, error) {
	if limit.MaxOrders > math.MaxUint {
		return policies.RateLimit{}, fmt.Errorf(
			"engine: rate_limit max_orders %d exceeds platform uint", limit.MaxOrders)
	}
	return policies.RateLimit{MaxOrders: uint(limit.MaxOrders), Window: limit.Window}, nil
}

// orderSizeValue extracts the engine order-size limit from a typed order-size
// barrier.
func orderSizeValue(limit domain.LimitOrderSize) (policies.OrderSizeLimit, error) {
	out := policies.OrderSizeLimit{
		MaxQuantity: optional.None[param.Quantity](),
		MaxNotional: optional.None[param.Volume](),
	}

	if limit.MaxQuantity != "" {
		if err := domain.ValidateDecimalText(limit.MaxQuantity); err != nil {
			return policies.OrderSizeLimit{}, domain.Internal(fmt.Errorf("engine: order_size_limit max_quantity: %w", err))
		}
		q, err := param.NewQuantityFromString(limit.MaxQuantity)
		if err != nil {
			return policies.OrderSizeLimit{}, fmt.Errorf(
				"engine: order_size_limit max_quantity %q: %w", limit.MaxQuantity, err)
		}
		out.MaxQuantity = optional.Some(q)
	}
	if limit.MaxNotional != "" {
		if err := domain.ValidateDecimalText(limit.MaxNotional); err != nil {
			return policies.OrderSizeLimit{}, domain.Internal(fmt.Errorf("engine: order_size_limit max_notional: %w", err))
		}
		n, err := param.NewVolumeFromString(limit.MaxNotional)
		if err != nil {
			return policies.OrderSizeLimit{}, fmt.Errorf(
				"engine: order_size_limit max_notional %q: %w", limit.MaxNotional, err)
		}
		out.MaxNotional = optional.Some(n)
	}
	return out, nil
}

// positionLimitValue holds the two independent ceilings of one position
// barrier.
type positionLimitValue struct {
	asset       param.Asset
	maxPosition positionCeiling
	maxShort    positionCeiling
}

// positionCeiling is one ceiling as configured; the zero value is unset. A
// changed text is a change to apply.
type positionCeiling struct {
	text     string
	quantity optional.Option[param.Quantity]
}

func newPositionCeiling(field, text string) (positionCeiling, error) {
	if text == "" {
		return positionCeiling{}, nil
	}
	if err := domain.ValidateDecimalText(text); err != nil {
		return positionCeiling{}, domain.Internal(fmt.Errorf("engine: position_limit %s: %w", field, err))
	}
	quantity, err := param.NewQuantityFromString(text)
	if err != nil {
		return positionCeiling{}, fmt.Errorf("engine: position_limit %s %q: %w", field, text, err)
	}
	return positionCeiling{text: text, quantity: optional.Some(quantity)}, nil
}

func positionLimitValues(
	limits []domain.LimitPosition, res idResolver,
) (map[accountAssetKey]positionLimitValue, error) {
	values := make(map[accountAssetKey]positionLimitValue, len(limits))
	for _, limit := range limits {
		mode, err := ruleMode(limit.Mode)
		if err != nil {
			return nil, fmt.Errorf("engine: position_limit: %w", err)
		}
		if err := limit.Validate(); err != nil {
			return nil, fmt.Errorf("engine: position_limit: %w", err)
		}
		account, err := res.account(limit.Account)
		if err != nil {
			return nil, fmt.Errorf("engine: position_limit: %w", err)
		}
		asset, err := res.asset(limit.Asset)
		if err != nil {
			return nil, fmt.Errorf("engine: position_limit: %w", err)
		}
		maxPosition, err := newPositionCeiling("max_position", limit.MaxPosition)
		if err != nil {
			return nil, err
		}
		maxShort, err := newPositionCeiling("max_short", limit.MaxShort)
		if err != nil {
			return nil, err
		}
		key := accountAssetKey{account: account, asset: asset.Safe(), mode: mode}
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf(
				"engine: position_limit duplicate pair (%q, %q) for mode %q: %w",
				limit.Account, limit.Asset, limit.Mode, domain.ErrInvalid,
			)
		}
		values[key] = positionLimitValue{
			asset: asset, maxPosition: maxPosition, maxShort: maxShort,
		}
	}
	return values, nil
}

// mergeOrderSizeValue combines complementary caps on one SDK barrier key and
// rejects the same metric appearing twice on that key.
func mergeOrderSizeValue(
	current, incoming policies.OrderSizeLimit, key string,
) (policies.OrderSizeLimit, error) {
	if current.MaxQuantity.IsSet() && incoming.MaxQuantity.IsSet() {
		return policies.OrderSizeLimit{}, fmt.Errorf(
			"engine: duplicate order_size_limit max_quantity for %s: %w",
			key,
			domain.ErrInvalid,
		)
	}
	if current.MaxNotional.IsSet() && incoming.MaxNotional.IsSet() {
		return policies.OrderSizeLimit{}, fmt.Errorf(
			"engine: duplicate order_size_limit max_notional for %s: %w",
			key,
			domain.ErrInvalid,
		)
	}
	if incoming.MaxQuantity.IsSet() {
		current.MaxQuantity = incoming.MaxQuantity
	}
	if incoming.MaxNotional.IsSet() {
		current.MaxNotional = incoming.MaxNotional
	}
	return current, nil
}

func spotFundsPnlBoundsBarrier(
	limit domain.LimitSpotFundsPnlBounds,
	res idResolver,
) (policies.SpotFundsPnlBoundsBarrier, error) {
	mode, err := ruleMode(limit.Mode)
	if err != nil {
		return policies.SpotFundsPnlBoundsBarrier{}, fmt.Errorf("engine: spot_funds_pnl_bounds: %w", err)
	}
	currency, err := res.asset(limit.Currency)
	if err != nil {
		return policies.SpotFundsPnlBoundsBarrier{}, err
	}
	lower, upper, err := pnlBoundOptions(
		limit.LowerBound,
		limit.UpperBound,
		"spot_funds_pnl_bounds",
	)
	if err != nil {
		return policies.SpotFundsPnlBoundsBarrier{}, err
	}
	return policies.SpotFundsPnlBoundsBarrier{
		Mode:       mode,
		Currency:   currency,
		LowerBound: lower,
		UpperBound: upper,
	}, nil
}

func pnlBoundOptions(
	lowerBound string,
	upperBound string,
	label string,
) (optional.Option[param.Pnl], optional.Option[param.Pnl], error) {
	lower := optional.None[param.Pnl]()
	upper := optional.None[param.Pnl]()
	if lowerBound != "" {
		if err := domain.ValidateDecimalText(lowerBound); err != nil {
			return lower, upper, domain.Internal(fmt.Errorf("engine: %s lower_bound: %w", label, err))
		}
		p, err := param.NewPnlFromString(lowerBound)
		if err != nil {
			return lower, upper, fmt.Errorf(
				"engine: %s lower_bound %q: %w", label, lowerBound, err)
		}
		lower = optional.Some(p)
	}
	if upperBound != "" {
		if err := domain.ValidateDecimalText(upperBound); err != nil {
			return lower, upper, domain.Internal(fmt.Errorf("engine: %s upper_bound: %w", label, err))
		}
		p, err := param.NewPnlFromString(upperBound)
		if err != nil {
			return lower, upper, fmt.Errorf(
				"engine: %s upper_bound %q: %w", label, upperBound, err)
		}
		upper = optional.Some(p)
	}
	return lower, upper, nil
}

// --- account adjustment translation ----------------------------------------

// accountAdjustmentFromRequest maps one domain adjustment request onto a single
// model.AccountAdjustment: a balance operation on req.Asset with optional
// average-entry-price, per-field absolute|delta amounts, and optional bounds.
func accountAdjustmentFromRequest(
	req domain.AdjustmentRequest,
	res idResolver,
) (model.AccountAdjustment, error) {
	if err := req.ValidateDecimals(domain.ValidateDecimalText); err != nil {
		return model.AccountAdjustment{}, err
	}
	asset, err := res.asset(req.Asset)
	if err != nil {
		return model.AccountAdjustment{}, err
	}

	balanceOp := model.AccountAdjustmentBalanceOperationValues{
		Asset: optional.Some(asset),
	}
	if req.AverageEntryPrice != "" {
		if err := domain.ValidateDecimalText(req.AverageEntryPrice); err != nil {
			return model.AccountAdjustment{}, fmt.Errorf("engine: adjustment average_entry_price: %w", err)
		}
		price, perr := param.NewPriceFromString(req.AverageEntryPrice)
		if perr != nil {
			return model.AccountAdjustment{}, fmt.Errorf(
				"engine: adjustment average_entry_price %q: %w: %w",
				req.AverageEntryPrice, perr, domain.ErrInvalid)
		}
		balanceOp.AverageEntryPrice = optional.Some(price)
	}
	if req.RealizedPnl != "" || req.RealizedPnlHaltReason != "" {
		pnlState, perr := pnlStateFrom(req.RealizedPnl, req.RealizedPnlHaltReason)
		if perr != nil {
			return model.AccountAdjustment{}, perr
		}
		balanceOp.RealizedPnl = optional.Some(pnlState)
	}

	if proceeds := req.ShortProceeds; proceeds != nil {
		if proceeds.Currency == "" {
			return model.AccountAdjustment{}, fmt.Errorf("engine: missing short proceeds currency: %w", domain.ErrInvalid)
		}
		currency, err := res.asset(proceeds.Currency)
		if err != nil {
			return model.AccountAdjustment{}, fmt.Errorf("engine: short proceeds currency: %w", err)
		}
		value, err := adjustmentAmountFrom(proceeds.Amount, "short proceeds")
		if err != nil {
			return model.AccountAdjustment{}, err
		}
		mapped := model.AccountAdjustmentShortProceeds{Currency: currency, Amount: value}
		if proceeds.CostBasis != "" {
			if err := domain.ValidateDecimalText(proceeds.CostBasis); err != nil {
				return model.AccountAdjustment{}, err
			}
			cost, err := param.NewCashFlowFromString(proceeds.CostBasis)
			if err != nil {
				return model.AccountAdjustment{}, fmt.Errorf("engine: short proceeds cost: %w: %w", err, domain.ErrInvalid)
			}
			mapped.CostBasis = optional.Some(cost)
		}
		balanceOp.ShortProceeds = optional.Some(mapped)
	}

	amount, err := adjustmentAmountValues(req)
	if err != nil {
		return model.AccountAdjustment{}, err
	}

	values := model.AccountAdjustmentValues{
		BalanceOperation: optional.Some(
			model.NewAccountAdjustmentBalanceOperationFromValues(balanceOp)),
		Amount: optional.Some(model.NewAccountAdjustmentAmountFromValues(amount)),
	}
	if bounds, ok, berr := adjustmentBoundsValues(req); berr != nil {
		return model.AccountAdjustment{}, berr
	} else if ok {
		values.Bounds = optional.Some(model.NewAccountAdjustmentBoundsFromValues(bounds))
	}

	// NewAccountAdjustmentFromValues never errors (the discriminated operation
	// makes a balance/position conflict unrepresentable), but thread it anyway.
	adjustment, err := model.NewAccountAdjustmentFromValues(values)
	if err != nil {
		return model.AccountAdjustment{}, fmt.Errorf("engine: build account adjustment: %w", err)
	}
	return adjustment, nil
}

func pnlStateFrom(value string, haltReason domain.PnlHaltReason) (model.PnlState, error) {
	if haltReason != "" {
		reason, err := pnlHaltReasonToSDK(haltReason)
		if err != nil {
			return model.PnlState{}, err
		}
		state, err := model.NewPnlHaltedState(reason)
		if err != nil {
			return model.PnlState{}, fmt.Errorf(
				"engine: adjustment realized_pnl halt %q: %w: %w",
				haltReason, err, domain.ErrInvalid,
			)
		}
		return state, nil
	}
	if err := domain.ValidateDecimalText(value); err != nil {
		return model.PnlState{}, fmt.Errorf("engine: adjustment realized_pnl: %w", err)
	}
	pnl, err := param.NewPnlFromString(value)
	if err != nil {
		return model.PnlState{}, fmt.Errorf(
			"engine: adjustment realized_pnl %q: %w: %w", value, err, domain.ErrInvalid,
		)
	}
	return model.NewPnlState(pnl), nil
}

func pnlHaltReasonToSDK(reason domain.PnlHaltReason) (model.PnlHaltReason, error) {
	switch reason {
	case domain.PnlHaltReasonMissingFx:
		return model.PnlHaltReasonMissingFx, nil
	case domain.PnlHaltReasonMissingAccountCurrency:
		return model.PnlHaltReasonMissingAccountCurrency, nil
	case domain.PnlHaltReasonMissingInitialPnl:
		return model.PnlHaltReasonMissingInitialPnl, nil
	case domain.PnlHaltReasonMissingCostBasis:
		return model.PnlHaltReasonMissingCostBasis, nil
	case domain.PnlHaltReasonArithmeticOverflow:
		return model.PnlHaltReasonArithmeticOverflow, nil
	default:
		return 0, fmt.Errorf("engine: unsupported realized_pnl halt %q: %w", reason, domain.ErrInvalid)
	}
}

// adjustmentAmountValues maps the per-field balance/held/incoming amounts of a
// request onto the binding's amount values, each as an absolute or delta.
func adjustmentAmountValues(
	req domain.AdjustmentRequest,
) (model.AccountAdjustmentAmountValues, error) {
	var values model.AccountAdjustmentAmountValues
	if req.Balance != nil {
		amt, err := adjustmentAmountFrom(*req.Balance, "balance")
		if err != nil {
			return values, err
		}
		values.Balance = optional.Some(amt)
	}
	if req.Held != nil {
		amt, err := adjustmentAmountFrom(*req.Held, "held")
		if err != nil {
			return values, err
		}
		values.Held = optional.Some(amt)
	}
	if req.Incoming != nil {
		amt, err := adjustmentAmountFrom(*req.Incoming, "incoming")
		if err != nil {
			return values, err
		}
		values.Incoming = optional.Some(amt)
	}
	return values, nil
}

// adjustmentAmountFrom maps one domain amount field onto a param.AdjustmentAmount,
// honoring its absolute|delta mode.
func adjustmentAmountFrom(
	a domain.AdjustmentAmount, field string,
) (param.AdjustmentAmount, error) {
	if err := domain.ValidateDecimalText(a.Value); err != nil {
		return param.AdjustmentAmount{}, fmt.Errorf("engine: adjustment %s value: %w", field, err)
	}
	size, err := param.NewPositionSizeFromString(a.Value)
	if err != nil {
		return param.AdjustmentAmount{}, fmt.Errorf(
			"engine: adjustment %s value %q: %w: %w", field, a.Value, err, domain.ErrInvalid)
	}
	switch a.Mode {
	case domain.AdjustmentModeAbsolute:
		return param.NewAbsoluteAdjustmentAmount(size), nil
	case domain.AdjustmentModeDelta:
		return param.NewDeltaAdjustmentAmount(size), nil
	default:
		return param.AdjustmentAmount{}, fmt.Errorf(
			"engine: adjustment %s unknown mode %q: %w", field, a.Mode, domain.ErrInvalid)
	}
}

// adjustmentBoundsValues maps the optional per-field bounds of a request onto
// the binding's bounds values. The bool is false when the request set no bound.
func adjustmentBoundsValues(
	req domain.AdjustmentRequest,
) (model.AccountAdjustmentBoundsValues, bool, error) {
	var values model.AccountAdjustmentBoundsValues
	hasBound := false
	set := func(b *domain.AdjustmentBounds, field string,
		lower, upper *optional.Option[param.PositionSize],
	) error {
		if b == nil {
			return nil
		}
		if b.Lower != "" {
			if err := domain.ValidateDecimalText(b.Lower); err != nil {
				return fmt.Errorf("engine: adjustment %s lower bound: %w", field, err)
			}
			v, err := param.NewPositionSizeFromString(b.Lower)
			if err != nil {
				return fmt.Errorf(
					"engine: adjustment %s lower bound %q: %w: %w", field, b.Lower, err, domain.ErrInvalid)
			}
			*lower = optional.Some(v)
			hasBound = true
		}
		if b.Upper != "" {
			if err := domain.ValidateDecimalText(b.Upper); err != nil {
				return fmt.Errorf("engine: adjustment %s upper bound: %w", field, err)
			}
			v, err := param.NewPositionSizeFromString(b.Upper)
			if err != nil {
				return fmt.Errorf(
					"engine: adjustment %s upper bound %q: %w: %w", field, b.Upper, err, domain.ErrInvalid)
			}
			*upper = optional.Some(v)
			hasBound = true
		}
		return nil
	}
	if err := set(req.BalanceBounds, "balance", &values.BalanceLower, &values.BalanceUpper); err != nil {
		return values, false, err
	}
	if err := set(req.HeldBounds, "held", &values.HeldLower, &values.HeldUpper); err != nil {
		return values, false, err
	}
	if err := set(req.IncomingBounds, "incoming", &values.IncomingLower, &values.IncomingUpper); err != nil {
		return values, false, err
	}
	return values, hasBound, nil
}

// adjustmentOutcomes matches SDK entries to requests in order. Bounds
// alone consume no entry but retain their result slot.
func adjustmentOutcomes(
	reqs []domain.AdjustmentRequest,
	outcomes []accountadjustment.Outcome,
	blocks []domain.AccountBlock,
	res idResolver,
) ([]fwengine.AdjustmentResult, error) {
	results := make([]fwengine.AdjustmentResult, len(reqs))
	for i, req := range reqs {
		results[i].AccountBlocks = blocks
		if !req.HasValue() {
			continue
		}
		if len(outcomes) == 0 {
			return nil, fmt.Errorf("engine: missing adjustment outcome at index %d for %q", i, req.Asset)
		}
		entry := outcomes[0].Entry
		outcomes = outcomes[1:]
		asset, err := res.assetAlias(entry.Asset)
		if err != nil {
			return nil, err
		}
		if asset != req.Asset {
			return nil, fmt.Errorf("engine: adjustment %d returned asset %q, want %q", i, asset, req.Asset)
		}
		accepted, err := outcomeAcceptedFromEntry(entry, res)
		if err != nil {
			return nil, err
		}
		if err := adjustoutcome.Validate(req, accepted); err != nil {
			return nil, fmt.Errorf("engine: adjustment %d for %q: %w", i, asset, err)
		}
		results[i].Accepted = &accepted
	}
	if len(outcomes) != 0 {
		return nil, fmt.Errorf("engine: %d extra adjustment outcomes", len(outcomes))
	}
	return results, nil
}

// balanceOutcomesFromList validates one phase and groups proceeds per asset
// in reported order.
func balanceOutcomesFromList(
	outcomes []accountadjustment.Outcome,
	base, quote string,
	res idResolver,
) ([]fwengine.BalanceOutcome, error) {
	result := make([]fwengine.BalanceOutcome, 0, len(outcomes))
	byAsset := make(map[string]int)
	currencies := make(map[[2]string]bool)
	for _, outcome := range outcomes {
		entry := outcome.Entry
		asset, err := res.assetAlias(entry.Asset)
		if err != nil {
			return nil, err
		}
		accepted, err := outcomeAcceptedFromEntry(entry, res)
		if err != nil {
			return nil, err
		}
		index, seen := byAsset[asset]
		if proceeds, ok := entry.ShortProceeds.Get(); ok {
			if asset == "" {
				return nil, fmt.Errorf("engine: short proceeds on asset without a code")
			}
			if asset != base && proceeds.Amount.Delta.Compare(param.NewPositionSizeZero()) >= 0 {
				return nil, fmt.Errorf("engine: non-decreasing short proceeds on non-base asset %q", asset)
			}
			change := accepted.ShortProceeds[0]
			key := [2]string{asset, change.Currency}
			if currencies[key] {
				return nil, fmt.Errorf("engine: repeated short proceeds currency %q", change.Currency)
			}
			currencies[key] = true
			if seen {
				main := &result[index].Outcome
				if len(main.ShortProceeds) == 0 || entry.Balance.IsSet() || entry.Held.IsSet() ||
					entry.Incoming.IsSet() || entry.RealizedPnl.IsSet() || entry.AverageEntryPrice.IsSet() {
					return nil, fmt.Errorf("engine: invalid additional short proceeds entry for %q", asset)
				}
				main.ShortProceeds = append(main.ShortProceeds, change)
				continue
			}
		}
		if seen {
			return nil, fmt.Errorf("engine: repeated balance outcome for %q", asset)
		}
		byAsset[asset] = len(result)
		result = append(result, fwengine.BalanceOutcome{Asset: asset, Outcome: accepted})
	}
	return result, nil
}

func mergeBalanceOutcomes(phases ...[]fwengine.BalanceOutcome) ([]fwengine.BalanceOutcome, error) {
	merged := make([]fwengine.BalanceOutcome, 0)
	byAsset := make(map[string]int)
	for _, phase := range phases {
		for _, outcome := range phase {
			if outcome.Asset == "" {
				return nil, fmt.Errorf("engine: merge balance outcome without asset")
			}
			index, ok := byAsset[outcome.Asset]
			if !ok {
				byAsset[outcome.Asset] = len(merged)
				merged = append(merged, outcome)
				continue
			}
			combined, err := mergeAcceptedOutcomes(
				merged[index].Outcome, outcome.Outcome,
			)
			if err != nil {
				return nil, fmt.Errorf("engine: merge balance outcome %q: %w", outcome.Asset, err)
			}
			merged[index].Outcome = combined
		}
	}
	return merged, nil
}

func mergeAcceptedOutcomes(
	current, next domain.AdjustmentOutcomeAccepted,
) (domain.AdjustmentOutcomeAccepted, error) {
	var err error
	if current.BalanceDelta, err = mergeOutcomeDelta(
		current.BalanceDelta, next.BalanceDelta, param.NewPositionSizeFromString,
	); err != nil {
		return domain.AdjustmentOutcomeAccepted{}, err
	}
	if current.HeldDelta, err = mergeOutcomeDelta(
		current.HeldDelta, next.HeldDelta, param.NewPositionSizeFromString,
	); err != nil {
		return domain.AdjustmentOutcomeAccepted{}, err
	}
	if current.IncomingDelta, err = mergeOutcomeDelta(
		current.IncomingDelta, next.IncomingDelta, param.NewPositionSizeFromString,
	); err != nil {
		return domain.AdjustmentOutcomeAccepted{}, err
	}
	if current.RealizedPnlDelta, err = mergeOutcomeDelta(
		current.RealizedPnlDelta, next.RealizedPnlDelta, param.NewPnlFromString,
	); err != nil {
		return domain.AdjustmentOutcomeAccepted{}, err
	}
	if next.BalanceResult != "" {
		current.BalanceResult = next.BalanceResult
	}
	if next.HeldResult != "" {
		current.HeldResult = next.HeldResult
	}
	if next.IncomingResult != "" {
		current.IncomingResult = next.IncomingResult
	}
	if next.RealizedPnlHaltReason != "" {
		current.RealizedPnlResult = ""
		current.RealizedPnlHaltReason = next.RealizedPnlHaltReason
	} else if next.RealizedPnlResult != "" {
		current.RealizedPnlResult = next.RealizedPnlResult
		current.RealizedPnlHaltReason = ""
	}
	if next.AverageEntryPrice != "" {
		current.AverageEntryPrice = next.AverageEntryPrice
	}
	for _, first := range current.ShortProceeds {
		for _, second := range next.ShortProceeds {
			if first.Currency == second.Currency {
				return domain.AdjustmentOutcomeAccepted{}, fmt.Errorf("repeated short proceeds currency %q across phases", first.Currency)
			}
		}
	}
	current.ShortProceeds = slices.Concat(current.ShortProceeds, next.ShortProceeds)
	return current, nil
}

// Merge with the same precision as the two SDK settlement phases.
func mergeOutcomeDelta[Amount interface {
	CheckedAdd(Amount) (Amount, error)
	String() string
}](current, next string, parse func(string) (Amount, error)) (string, error) {
	if current == "" {
		return next, nil
	}
	if next == "" {
		return current, nil
	}
	sum, err := domain.AddEngineAmounts(current, next, parse)
	if err != nil {
		return "", err
	}
	return sum.String(), nil
}

func outcomeAcceptedFromEntry(
	entry accountadjustment.AccountOutcomeEntry,
	res idResolver,
) (domain.AdjustmentOutcomeAccepted, error) {
	var result domain.AdjustmentOutcomeAccepted
	if proceeds, ok := entry.ShortProceeds.Get(); ok {
		currency, err := res.assetAlias(proceeds.Currency)
		if err != nil {
			return result, fmt.Errorf("engine: short proceeds currency: %w", err)
		}
		if currency == "" {
			return result, fmt.Errorf("engine: empty short proceeds currency code for id %s", proceeds.Currency.Safe())
		}
		if proceeds.Amount.Absolute.Compare(param.NewPositionSizeZero()) < 0 {
			return result, fmt.Errorf("engine: negative short proceeds in %q", currency)
		}
		result.ShortProceeds = []domain.ShortProceedsOutcome{{
			Currency: currency,
			Delta:    proceeds.Amount.Delta.String(),
			Absolute: proceeds.Amount.Absolute.String(),
		}}
		if cost, ok := proceeds.CostBasis.Get(); ok {
			if proceeds.Amount.Absolute.IsZero() {
				return result, fmt.Errorf("engine: cost on empty short proceeds in %q", currency)
			}
			result.ShortProceeds[0].CostBasis = cost.String()
		}
	}
	if amt, ok := entry.Balance.Get(); ok {
		result.BalanceDelta = amt.Delta.String()
		result.BalanceResult = amt.Absolute.String()
	}
	if amt, ok := entry.Held.Get(); ok {
		result.HeldDelta = amt.Delta.String()
		result.HeldResult = amt.Absolute.String()
	}
	if amt, ok := entry.Incoming.Get(); ok {
		result.IncomingDelta = amt.Delta.String()
		result.IncomingResult = amt.Absolute.String()
	}
	if pnlOutcome, ok := entry.RealizedPnl.Get(); ok {
		if haltReason, halted := pnlOutcome.HaltReason(); halted {
			asset, err := res.assetAlias(entry.Asset)
			if err != nil {
				return domain.AdjustmentOutcomeAccepted{}, err
			}
			reason, err := pnlHaltReasonFromSDK(haltReason)
			if err != nil {
				return domain.AdjustmentOutcomeAccepted{}, fmt.Errorf(
					"engine: outcome for asset %q: %w", asset, err,
				)
			}
			result.RealizedPnlHaltReason = reason
		} else if amount, computed := pnlOutcome.Amount(); computed {
			result.RealizedPnlDelta = amount.Delta.String()
			result.RealizedPnlResult = amount.Absolute.String()
		}
	}
	if price, ok := entry.AverageEntryPrice.Get(); ok {
		result.AverageEntryPrice = price.String()
	}
	return result, nil
}

// spotFundsAccountPnlFromList picks the authoritative account P&L the engine
// published for the settling account, as a value and its halt reason.
//
// Precedence and publication are two jobs. An outcome reporting no change ranks
// below one that does, so it never preempts a halt the engine reports for the
// same account afterwards. Its absolute is still the engine's own number: when
// nothing outranks it, it is published, so a realization landing on zero reaches
// storage as "0" instead of absence. An empty value keeps the stored one, which
// is what an unchanged number restates anyway.
func spotFundsAccountPnlFromList(
	account param.AccountID,
	outcomes []accountadjustment.AccountPnlOutcome,
) (string, domain.PnlHaltReason, error) {
	selected := false
	var pnl string
	var unchangedPnl string
	var haltReason domain.PnlHaltReason
	for _, outcome := range outcomes {
		if outcome.AccountID != account {
			slog.Warn(
				"skip spot funds account pnl outcome",
				"account_id", outcome.AccountID,
				"reason", "account does not match execution report",
			)
			continue
		}
		amount, computed := outcome.Amount()
		if computed && amount.Delta.IsZero() {
			if unchangedPnl == "" {
				unchangedPnl = amount.Absolute.String()
			}
			continue
		}
		if selected {
			slog.Warn(
				"skip spot funds account pnl outcome",
				"account_id", outcome.AccountID,
				"reason", "matching outcome was already selected",
			)
			continue
		}
		selected = true
		if engineHaltReason, halted := outcome.HaltReason(); halted {
			reason, err := pnlHaltReasonFromSDK(engineHaltReason)
			if err != nil {
				return "", "", fmt.Errorf("engine: account pnl outcome: %w", err)
			}
			haltReason = reason
		} else if computed {
			pnl = amount.Absolute.String()
		}
	}
	if !selected {
		return unchangedPnl, "", nil
	}
	return pnl, haltReason, nil
}

// pnlHaltReasonFromSDK maps an engine halt reason onto its domain constant.
//
// A reason this seam does not know is an engine/Officer version mismatch, not
// operator input: substituting a placeholder would persist a halt that
// pnlHaltReasonToSDK cannot replay, blocking the next engine rebuild. Fail here
// instead, so a new engine reason must be added to both directions at once.
func pnlHaltReasonFromSDK(
	reason model.PnlHaltReason,
) (domain.PnlHaltReason, error) {
	switch reason {
	case model.PnlHaltReasonMissingFx:
		return domain.PnlHaltReasonMissingFx, nil
	case model.PnlHaltReasonMissingAccountCurrency:
		return domain.PnlHaltReasonMissingAccountCurrency, nil
	case model.PnlHaltReasonMissingInitialPnl:
		return domain.PnlHaltReasonMissingInitialPnl, nil
	case model.PnlHaltReasonMissingCostBasis:
		return domain.PnlHaltReasonMissingCostBasis, nil
	case model.PnlHaltReasonArithmeticOverflow:
		return domain.PnlHaltReasonArithmeticOverflow, nil
	default:
		return "", fmt.Errorf("engine: unrecognized realized_pnl halt reason %d", reason)
	}
}

// outcomeRejectedFrom maps a batch error onto the domain rejected outcome,
// carrying the index of the adjustment the engine stopped on so the reject stays
// attributable to its request.
//
// A batch error without a reject is a broken engine contract: the batch failed
// and named no cause, and Officer has no answer to put in its place.
func outcomeRejectedFrom(
	batch reject.AccountAdjustmentBatchError, res idResolver,
) (domain.AdjustmentOutcomeRejected, error) {
	if len(batch.Rejects) == 0 {
		return domain.AdjustmentOutcomeRejected{}, fmt.Errorf(
			"engine: account adjustment batch rejected at index %d without a reject",
			batch.FailedAdjustmentIndex)
	}
	rejected, err := adjustmentRejectFrom(batch.Rejects[0], res)
	if err != nil {
		return domain.AdjustmentOutcomeRejected{}, err
	}
	rejected.FailedAdjustmentIndex = batch.FailedAdjustmentIndex
	return rejected, nil
}

// adjustmentRejectFrom maps one binding reject onto the domain rejected outcome.
func adjustmentRejectFrom(
	r reject.Reject, res idResolver,
) (domain.AdjustmentOutcomeRejected, error) {
	details, err := res.assetCodesMatching(sanitizeText(r.Details), adjustmentAssetText)
	if err != nil {
		return domain.AdjustmentOutcomeRejected{}, err
	}
	return domain.AdjustmentOutcomeRejected{
		Code:    rejectCodeName(r.Code),
		Scope:   rejectScopeName(r.Scope),
		Policy:  r.Policy,
		Reason:  sanitizeText(r.Reason),
		Details: details,
	}, nil
}

// --- order translation ------------------------------------------------------

// orderModelFromAccount maps a domain order onto a model.Order operation view:
// instrument (base/quote), the already resolved engine account id, side, trade
// amount (quantity or volume), and the optional limit price (omitted for market
// orders).
func orderModelFromAccount(
	o domain.Order,
	account param.AccountID,
	res idResolver,
) (model.Order, error) {
	if err := o.ValidateDecimalTexts(); err != nil {
		return model.Order{}, err
	}
	base, err := res.asset(o.BaseAsset)
	if err != nil {
		return model.Order{}, err
	}
	quote, err := res.asset(o.QuoteAsset)
	if err != nil {
		return model.Order{}, err
	}
	side, err := orderSide(o.Side)
	if err != nil {
		return model.Order{}, err
	}
	amount, err := tradeAmountFrom(o.AmountKind, o.AmountValue)
	if err != nil {
		return model.Order{}, err
	}

	order := model.NewOrder()
	view := order.EnsureOperationView()
	view.SetInstrument(param.NewInstrument(base, quote))
	view.SetAccountID(account)
	view.SetSide(side)
	view.SetTradeAmount(amount)
	if o.Price != "" {
		if err := domain.ValidateDecimalText(o.Price); err != nil {
			return model.Order{}, fmt.Errorf("engine: order price: %w", err)
		}
		price, perr := param.NewPriceFromString(o.Price)
		if perr != nil {
			return model.Order{}, fmt.Errorf(
				"engine: order price %q: %w: %w", o.Price, perr, domain.ErrInvalid)
		}
		view.SetPrice(price)
	}
	return order, nil
}

// orderSide maps a domain order side onto a param.Side.
func orderSide(side domain.OrderSide) (param.Side, error) {
	switch side {
	case domain.OrderSideBuy:
		return param.SideBuy, nil
	case domain.OrderSideSell:
		return param.SideSell, nil
	default:
		return 0, fmt.Errorf("engine: unknown order side %q: %w", side, domain.ErrInvalid)
	}
}

// tradeAmountFrom maps a domain amount kind and value onto a param.TradeAmount.
func tradeAmountFrom(kind domain.OrderAmountKind, value string) (param.TradeAmount, error) {
	switch kind {
	case domain.OrderAmountKindQuantity:
		if err := domain.ValidateDecimalText(value); err != nil {
			return param.TradeAmount{}, fmt.Errorf("engine: order quantity: %w", err)
		}
		q, err := param.NewQuantityFromString(value)
		if err != nil {
			return param.TradeAmount{}, fmt.Errorf(
				"engine: order quantity %q: %w: %w", value, err, domain.ErrInvalid)
		}
		return param.NewQuantityTradeAmount(q), nil
	case domain.OrderAmountKindVolume:
		if err := domain.ValidateDecimalText(value); err != nil {
			return param.TradeAmount{}, fmt.Errorf("engine: order volume: %w", err)
		}
		v, err := param.NewVolumeFromString(value)
		if err != nil {
			return param.TradeAmount{}, fmt.Errorf(
				"engine: order volume %q: %w: %w", value, err, domain.ErrInvalid)
		}
		return param.NewVolumeTradeAmount(v), nil
	default:
		return param.TradeAmount{}, fmt.Errorf(
			"engine: unknown order amount kind %q: %w", kind, domain.ErrInvalid)
	}
}

// orderRejectsFrom maps a binding reject slice onto domain order rejects.
func orderRejectsFrom(
	rejects []reject.Reject, res idResolver,
) ([]domain.OrderReject, error) {
	out := make([]domain.OrderReject, 0, len(rejects))
	for _, r := range rejects {
		mapped, err := orderRejectFrom(r, res)
		if err != nil {
			return nil, err
		}
		out = append(out, mapped)
	}
	return out, nil
}

func orderRejectFrom(r reject.Reject, res idResolver) (domain.OrderReject, error) {
	details, err := res.assetCodesIn(sanitizeText(r.Details))
	if err != nil {
		return domain.OrderReject{}, err
	}
	return domain.OrderReject{
		Code:    rejectCodeName(r.Code),
		Scope:   rejectScopeName(r.Scope),
		Policy:  r.Policy,
		Reason:  sanitizeText(r.Reason),
		Details: details,
	}, nil
}

func spotFundsLimitMode(mode domain.SpotFundsLimitMode) (policies.SpotFundsLimitMode, error) {
	switch mode {
	case domain.SpotFundsLimitModeEnforce:
		return policies.SpotFundsLimitModeEnforce, nil
	case domain.SpotFundsLimitModeReviewWithHold:
		return policies.SpotFundsLimitModeReviewWithHold, nil
	case domain.SpotFundsLimitModeReviewWithoutHold:
		return policies.SpotFundsLimitModeReviewWithoutHold, nil
	case domain.SpotFundsLimitModeTrackOnly:
		return policies.SpotFundsLimitModeTrackOnly, nil
	default:
		return 0, fmt.Errorf("engine: unsupported spot funds limit mode %q", mode)
	}
}

// ruleMode maps a domain rule mode to its SDK value.
func ruleMode(mode domain.RuleMode) (reject.RuleMode, error) {
	switch mode {
	case domain.RuleModeReject:
		return reject.RuleModeReject, nil
	case domain.RuleModeReviewWithoutHold:
		return reject.RuleModeReviewWithoutHold, nil
	case domain.RuleModeReviewWithHold:
		return reject.RuleModeReviewWithHold, nil
	default:
		return 0, fmt.Errorf("engine: unsupported rule mode %q", mode)
	}
}

func ruleModeFrom(mode reject.RuleMode) (domain.RuleMode, error) {
	switch mode {
	case reject.RuleModeReject:
		return domain.RuleModeReject, nil
	case reject.RuleModeReviewWithHold:
		return domain.RuleModeReviewWithHold, nil
	case reject.RuleModeReviewWithoutHold:
		return domain.RuleModeReviewWithoutHold, nil
	default:
		return "", fmt.Errorf("engine: unknown rule mode %d", mode)
	}
}

func reviewMarksFrom(marks []reject.Reject, res idResolver) ([]domain.ReviewMark, error) {
	out := make([]domain.ReviewMark, 0, len(marks))
	for _, mark := range marks {
		mode, err := ruleModeFrom(mark.Mode)
		if err != nil {
			return nil, err
		}
		if mode == domain.RuleModeReject {
			return nil, fmt.Errorf("engine: reject mode in review marks")
		}
		mapped, err := orderRejectFrom(mark, res)
		if err != nil {
			return nil, err
		}
		out = append(out, domain.ReviewMark{OrderReject: mapped, Mode: mode})
	}
	return out, nil
}

// --- execution report translation -------------------------------------------

func executionTrade(priceText, quantityText string) (model.ExecutionReportTrade, error) {
	if err := domain.ValidateDecimalText(priceText); err != nil {
		return model.ExecutionReportTrade{}, fmt.Errorf("engine: fill price: %w", err)
	}
	price, err := param.NewPriceFromString(priceText)
	if err != nil {
		return model.ExecutionReportTrade{}, fmt.Errorf(
			"engine: fill price %q: %w: %w", priceText, err, domain.ErrInvalid)
	}
	if err := domain.ValidateDecimalText(quantityText); err != nil {
		return model.ExecutionReportTrade{}, fmt.Errorf("engine: fill quantity: %w", err)
	}
	quantity, err := param.NewQuantityFromString(quantityText)
	if err != nil {
		return model.ExecutionReportTrade{}, fmt.Errorf(
			"engine: fill quantity %q: %w: %w", quantityText, err, domain.ErrInvalid)
	}
	return model.NewExecutionReportTrade(price, quantity), nil
}

// executionReportWithLock maps a domain execution-report input onto a
// model.ExecutionReport: the operation (instrument/account/side) and the fill
// (last trade price+quantity, the reservation before settlement, the terminal
// status flag, and the original engine pre-trade lock). Caller-reported leaves
// remain separate for persistence. The account is resolved to its stored
// engine id.
func executionReportWithLock(
	in domain.ExecutionReportInput,
	lock pretrade.Lock,
	before param.TradeAmount,
	res idResolver,
) (model.ExecutionReport, error) {
	account, err := res.account(in.Account)
	if err != nil {
		return model.ExecutionReport{}, err
	}
	if err := in.ValidateDecimalTexts(); err != nil {
		return model.ExecutionReport{}, err
	}
	base, err := res.asset(in.BaseAsset)
	if err != nil {
		return model.ExecutionReport{}, err
	}
	quote, err := res.asset(in.QuoteAsset)
	if err != nil {
		return model.ExecutionReport{}, err
	}
	side, err := orderSide(in.Side)
	if err != nil {
		return model.ExecutionReport{}, err
	}
	targetStatus := in.OrderStatus
	isFinal := domain.OrderStatusTerminal(targetStatus)
	if !before.IsQuantity() && !before.IsVolume() {
		return model.ExecutionReport{}, errors.New("engine: missing reserved amount before report")
	}
	hasFill, err := executionReportHasFill(in)
	if err != nil {
		return model.ExecutionReport{}, err
	}
	if !hasFill && (targetStatus == domain.OrderStatusFilled ||
		targetStatus == domain.OrderStatusPartiallyFilled) {
		return model.ExecutionReport{}, fmt.Errorf(
			"engine: fill status %q requires fill price and quantity: %w",
			targetStatus, domain.ErrInvalid)
	}
	report := model.NewExecutionReport()
	op := report.EnsureOperationView()
	op.SetInstrument(param.NewInstrument(base, quote))
	op.SetAccountID(account)
	op.SetSide(side)

	fill := report.EnsureFillView()
	if hasFill {
		trade, err := executionTrade(in.FillPrice, in.FillQuantity)
		if err != nil {
			return model.ExecutionReport{}, err
		}
		fill.SetLastTrade(trade)
	}
	// Commission is execution-report payload, not a LastTrade attribute. Keep
	// this outside hasFill so commission-only corrections reach SpotFunds.
	if in.Commission != nil {
		commission, err := commissionFrom(*in.Commission, res)
		if err != nil {
			return model.ExecutionReport{}, err
		}
		fill.SetFee(commission)
	}
	fill.SetReservedAmountBefore(before)
	fill.SetIsFinal(isFinal)
	if err := fill.SetLock(lock.Bytes()); err != nil {
		return model.ExecutionReport{}, fmt.Errorf("engine: execution report lock: %w", err)
	}
	return report, nil
}

func executionReportHasFill(in domain.ExecutionReportInput) (bool, error) {
	hasQuantity := in.FillQuantity != ""
	hasPrice := in.FillPrice != ""
	if hasQuantity != hasPrice {
		return false, fmt.Errorf(
			"engine: fill price and quantity must be provided together: %w",
			domain.ErrInvalid)
	}
	return hasQuantity, nil
}

func executionReportPersistenceFrom(
	in domain.ExecutionReportInput,
	blocks []domain.AccountBlock,
	outcomes []fwengine.BalanceOutcome,
	accountPnl string,
	accountPnlHaltReason domain.PnlHaltReason,
) fwengine.ExecutionReportPersistence {
	// The payload holds one reject slot while the engine may report several
	// blocks, so it carries none of them: every block travels whole in Blocks.
	// Filling the slot would mean picking one block and naming a scope the block
	// record does not carry.
	payload := domain.OrderEventPayload{
		FillQuantity:   in.FillQuantity,
		FillPrice:      in.FillPrice,
		FillLockPrice:  in.LockPrice,
		LeavesQuantity: in.LeavesQuantity,
		OrderStatus:    string(in.OrderStatus),
		Commission:     in.Commission,
	}

	events := make([]domain.OrderEvent, 0, 2)
	hasFill := in.FillQuantity != "" && in.FillPrice != ""
	if hasFill {
		events = append(events, domain.OrderEvent{
			Order:   in.Order,
			Type:    domain.OrderEventFill,
			Payload: payload,
		})
	} else if in.Commission != nil {
		events = append(events, domain.OrderEvent{
			Order:   in.Order,
			Type:    domain.OrderEventCommission,
			Payload: payload,
		})
	}
	if eventType, ok := domain.ExecutionReportStatusChangeEvent(in.OrderStatus); ok {
		events = append(events, domain.OrderEvent{
			Order:   in.Order,
			Type:    eventType,
			Payload: payload,
		})
	}

	var trade *domain.Trade
	if hasFill {
		trade = &domain.Trade{
			Order:      in.Order,
			Account:    in.Account,
			BaseAsset:  in.BaseAsset,
			QuoteAsset: in.QuoteAsset,
			Side:       in.Side,
			Quantity:   in.FillQuantity,
			Price:      in.FillPrice,
			LockPrice:  in.LockPrice,
			Commission: in.Commission,
		}
	}

	return fwengine.ExecutionReportPersistence{
		Trade:                trade,
		Commission:           in.Commission,
		OrderStatus:          in.OrderStatus,
		AccountPnl:           accountPnl,
		AccountPnlHaltReason: accountPnlHaltReason,
		Leaves:               in.LeavesQuantity,
		Balances:             executionBalanceSettlementsFrom(outcomes, trade),
		Events:               events,
		Blocks:               blocks,
	}
}

// executionBalanceSettlementsFrom marks the traded asset: a fill always answers
// with its resulting average, even when a fee in it cancels the quantity. A
// fill of zero leaves the position alone.
func executionBalanceSettlementsFrom(
	outcomes []fwengine.BalanceOutcome, trade *domain.Trade,
) []domain.BalanceSettlement {
	if len(outcomes) == 0 {
		return nil
	}
	filled := trade != nil && strings.ContainsAny(trade.Quantity, "123456789")
	settlements := make([]domain.BalanceSettlement, 0, len(outcomes))
	for _, outcome := range outcomes {
		settlements = append(settlements, domain.BalanceSettlement{
			Asset:           outcome.Asset,
			Outcome:         outcome.Outcome,
			AverageReported: filled && outcome.Asset == trade.BaseAsset,
		})
	}
	return settlements
}

func sdkFeeFromContractAmount(field, s string) (param.Fee, error) {
	if err := domain.ValidateDecimalText(s); err != nil {
		return param.Fee{}, fmt.Errorf("engine: %s: %w", field, err)
	}
	fee, err := param.NewFeeFromString(s)
	if err != nil {
		return param.Fee{}, fmt.Errorf("engine: %s %q: %w: %w", field, s, err, domain.ErrInvalid)
	}
	return fee, nil
}

func commissionFrom(c domain.Commission, res idResolver) (param.MonetaryAmount, error) {
	amount, err := sdkFeeFromContractAmount("commission amount", c.Amount)
	if err != nil {
		return param.MonetaryAmount{}, err
	}
	currency, err := res.asset(c.Currency)
	if err != nil {
		return param.MonetaryAmount{}, fmt.Errorf(
			"engine: commission currency %q: %w", c.Currency, err)
	}
	return param.NewMonetaryAmount(amount, currency), nil
}

// immediateFillQuantity returns the request quantity for a quantity order and
// the engine's applied base-asset delta for a volume order.
func immediateFillQuantity(
	o domain.Order, outcomes []fwengine.BalanceOutcome,
) (string, error) {
	switch o.AmountKind {
	case domain.OrderAmountKindQuantity:
		return o.AmountValue, nil
	case domain.OrderAmountKindVolume:
		var fillQuantity string
		for _, outcome := range outcomes {
			if outcome.Asset != o.BaseAsset {
				continue
			}
			var candidate string
			switch o.Side {
			case domain.OrderSideBuy:
				candidate = outcome.Outcome.IncomingDelta
			case domain.OrderSideSell:
				candidate = outcome.Outcome.HeldDelta
			default:
				return "", fmt.Errorf(
					"engine: volume immediate order has unsupported side %q",
					o.Side,
				)
			}
			if o.BaseAsset == o.QuoteAsset {
				if outcome.BaseQuantity == "" {
					return "", fmt.Errorf("engine: missing same-asset reservation base quantity")
				}
				candidate = outcome.BaseQuantity
			}
			if candidate == "" {
				continue
			}
			if fillQuantity != "" {
				return "", fmt.Errorf(
					"engine: volume immediate order has several base-asset deltas for "+
						"asset %q",
					o.BaseAsset,
				)
			}
			fillQuantity = candidate
		}
		if fillQuantity == "" {
			return "", fmt.Errorf(
				"engine: volume immediate order has no base-asset delta for asset %q",
				o.BaseAsset,
			)
		}
		return fillQuantity, nil
	default:
		return "", fmt.Errorf(
			"engine: unsupported immediate order amount kind %q",
			o.AmountKind,
		)
	}
}

func executionReportLock(caller []byte, order domain.Order) (pretrade.Lock, param.Price, error) {
	payload := caller
	if len(caller) == 0 {
		payload = order.Lock
	}
	if len(payload) == 0 {
		return pretrade.Lock{}, param.Price{}, fmt.Errorf(
			"engine: execution report carries no request or stored order lock: %w", domain.ErrInvalid,
		)
	}
	lock, err := unmarshalLock(payload)
	var price param.Price
	if err == nil && order.AmountKind == domain.OrderAmountKindVolume {
		price, err = reservationPrice(lock)
	}
	if err != nil {
		if len(caller) != 0 {
			return pretrade.Lock{}, param.Price{}, fmt.Errorf("execution report lock: %w: %w", err, domain.ErrInvalid)
		}
		return pretrade.Lock{}, param.Price{}, domain.Internal(fmt.Errorf("order %s lock: %w", order.ExternalID, err))
	}
	return lock, price, nil
}

// executionBlocksFrom maps the engine-recorded account blocks of a post-trade
// result onto domain blocks, stamping each with account (the binding's block
// record does not name the account).
func executionBlocksFrom(
	blocks []reject.AccountBlock, account domain.AccountID, res idResolver,
) ([]domain.AccountBlock, error) {
	out := make([]domain.AccountBlock, 0, len(blocks))
	for _, b := range blocks {
		details, err := res.assetCodesIn(sanitizeText(b.Details))
		if err != nil {
			return nil, err
		}
		out = append(out, domain.AccountBlock{
			Account: account,
			Policy:  sanitizeText(b.Policy),
			Code:    rejectCodeName(b.Code),
			Reason:  sanitizeText(b.Reason),
			Details: details,
		})
	}
	return out, nil
}

// policyConfigurationBlocksFrom maps blocks emitted while configuring one
// account's policy state. Configuration blocks name neither the Officer account
// nor the policy update's target in the generic binding result, so the adapter
// carries both across the engine boundary.
func policyConfigurationBlocksFrom(
	blocks []reject.AccountBlock, account domain.AccountID, policy string,
	res idResolver,
) ([]domain.AccountBlock, error) {
	out := make([]domain.AccountBlock, 0, len(blocks))
	for _, b := range blocks {
		blockPolicy := sanitizeText(b.Policy)
		if blockPolicy == "" {
			blockPolicy = policy
		}
		details, err := res.assetCodesIn(sanitizeText(b.Details))
		if err != nil {
			return nil, err
		}
		out = append(out, domain.AccountBlock{
			Account: account,
			Policy:  blockPolicy,
			Code:    rejectCodeName(b.Code),
			Reason:  sanitizeText(b.Reason),
			Details: details,
		})
	}
	return out, nil
}

func policyConfigurationBlockOutcomesFrom(
	outcomes []configure.AccountBlockOutcome, res idResolver, policy string,
) ([]domain.AccountBlock, error) {
	blocks := make([]domain.AccountBlock, 0, len(outcomes))
	for _, outcome := range outcomes {
		account, err := res.accountAlias(outcome.AccountID)
		if err != nil {
			return nil, err
		}
		accountBlocks, err := policyConfigurationBlocksFrom(
			[]reject.AccountBlock{outcome.Block}, account, policy, res,
		)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, accountBlocks...)
	}
	return blocks, nil
}

// accountBlockFrom maps a dry-run report's would-be account block onto a domain
// block, stamping it with account (the binding's block record does not name the
// account). It is the single-block counterpart of executionBlocksFrom, used by
// the pre-trade dry-run.
//
// block (report.AccountBlock()) is non-nil only when an account-scope reject
// would have latched a fresh block during this dry-run, e.g. a kill-switch
// policy tripping on the probe. A nil block is the engine's answer - nothing
// would latch - and is returned as nil: an account that is already kill-switched
// re-emits its standing block as an account-scope reject, which reaches the
// caller through the report's reject list, so there is nothing here to derive.
func accountBlockFrom(
	block *reject.AccountBlock, account domain.AccountID, res idResolver,
) (*domain.AccountBlock, error) {
	if block == nil {
		return nil, nil
	}
	details, err := res.assetCodesIn(sanitizeText(block.Details))
	if err != nil {
		return nil, err
	}
	return &domain.AccountBlock{
		Account: account,
		Policy:  sanitizeText(block.Policy),
		Code:    rejectCodeName(block.Code),
		Reason:  sanitizeText(block.Reason),
		Details: details,
	}, nil
}

// --- reject code/scope naming -----------------------------------------------

// sanitizeText coerces a binding-supplied reject/block string to valid,
// printable UTF-8: invalid byte sequences are dropped and control characters
// (including the C1 range) are stripped, preserving normal text and spaces. It
// is applied defensively at the officer boundary to every reject/block
// Reason/Details the engine surfaces.
//
// Root cause is upstream: the SDK Go binding returns garbage (non-UTF-8) reason/
// details for an account-blocked (Engine-scope) dry-run reject, so the control
// plane scrubs them here rather than render mojibake. An empty result is fine
// when the field was entirely garbage.
//
// Encoding is the only judgement made here. Whatever survives the scrub is the
// engine's own wording and is transcribed as is, including short values such as
// "0.5", ">10" or "-5%" that carry the whole answer; only the asset engine ids
// in Details are then replaced by their codes (assetCodesIn).
func sanitizeText(s string) string {
	if s == "" {
		return ""
	}
	valid := strings.ToValidUTF8(s, "")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, valid))
}

// rejectCodeName maps a binding reject code onto a stable lower-snake string for
// the control plane's persisted records. Unknown codes fall back to a numeric
// "code_<n>" form so a new SDK code never loses information.
func rejectCodeName(code reject.Code) string {
	if name, ok := rejectCodeNames[code]; ok {
		return name
	}
	return fmt.Sprintf("code_%d", uint32(code))
}

// accountBlockCauseFrom restores the SDK account-block value represented by a
// persisted Officer block. The reverse lookup is derived from rejectCodeNames
// so capture and restore cannot drift onto separate code vocabularies.
func accountBlockCauseFrom(block domain.AccountBlock) (reject.AccountBlock, error) {
	code, ok := rejectCodesByName[block.Code]
	if !ok {
		return reject.AccountBlock{}, fmt.Errorf(
			"unknown persisted account block code %q", block.Code,
		)
	}
	return reject.AccountBlock{
		Policy:  block.Policy,
		Code:    code,
		Reason:  block.Reason,
		Details: block.Details,
	}, nil
}

// rejectScopeName maps a binding reject scope onto a stable string.
func rejectScopeName(scope reject.Scope) string {
	switch scope {
	case reject.ScopeOrder:
		return "order"
	case reject.ScopeAccount:
		return "account"
	default:
		return fmt.Sprintf("scope_%d", uint8(scope))
	}
}

// rejectCodeNames is the stable name table for the binding's predefined reject
// codes. It is the persisted vocabulary, decoupled from the numeric enum values
// so a code reorder in the SDK cannot silently change stored strings.
var rejectCodeNames = map[reject.Code]string{
	reject.CodeMissingRequiredField:            domain.RejectCodeMissingRequiredField,
	reject.CodeInvalidFieldFormat:              domain.RejectCodeInvalidFieldFormat,
	reject.CodeInvalidFieldValue:               domain.RejectCodeInvalidFieldValue,
	reject.CodeUnsupportedOrderType:            domain.RejectCodeUnsupportedOrderType,
	reject.CodeUnsupportedTimeInForce:          domain.RejectCodeUnsupportedTimeInForce,
	reject.CodeUnsupportedOrderAttribute:       domain.RejectCodeUnsupportedOrderAttribute,
	reject.CodeDuplicateClientOrderID:          domain.RejectCodeDuplicateClientOrderID,
	reject.CodeTooLateToEnter:                  domain.RejectCodeTooLateToEnter,
	reject.CodeExchangeClosed:                  domain.RejectCodeExchangeClosed,
	reject.CodeUnknownInstrument:               domain.RejectCodeUnknownInstrument,
	reject.CodeUnknownAccount:                  domain.RejectCodeUnknownAccount,
	reject.CodeUnknownVenue:                    domain.RejectCodeUnknownVenue,
	reject.CodeUnknownClearingAccount:          domain.RejectCodeUnknownClearingAccount,
	reject.CodeUnknownCollateralAsset:          domain.RejectCodeUnknownCollateralAsset,
	reject.CodeInsufficientFunds:               domain.RejectCodeInsufficientFunds,
	reject.CodeInsufficientMargin:              domain.RejectCodeInsufficientMargin,
	reject.CodeInsufficientPosition:            domain.RejectCodeInsufficientPosition,
	reject.CodeCreditLimitExceeded:             domain.RejectCodeCreditLimitExceeded,
	reject.CodeRiskLimitExceeded:               domain.RejectCodeRiskLimitExceeded,
	reject.CodeOrderExceedsLimit:               domain.RejectCodeOrderExceedsLimit,
	reject.CodeOrderQtyExceedsLimit:            domain.RejectCodeOrderQtyExceedsLimit,
	reject.CodeOrderNotionalExceedsLimit:       domain.RejectCodeOrderNotionalExceedsLimit,
	reject.CodePositionLimitExceeded:           domain.RejectCodePositionLimitExceeded,
	reject.CodeConcentrationLimitExceeded:      domain.RejectCodeConcentrationLimitExceeded,
	reject.CodeLeverageLimitExceeded:           domain.RejectCodeLeverageLimitExceeded,
	reject.CodeRateLimitExceeded:               domain.RejectCodeRateLimitExceeded,
	reject.CodePnlKillSwitchTriggered:          domain.RejectCodePnlKillSwitchTriggered,
	reject.CodeAccountBlocked:                  domain.RejectCodeAccountBlocked,
	reject.CodeAccountNotAuthorized:            domain.RejectCodeAccountNotAuthorized,
	reject.CodeComplianceRestriction:           domain.RejectCodeComplianceRestriction,
	reject.CodeInstrumentRestricted:            domain.RejectCodeInstrumentRestricted,
	reject.CodeJurisdictionRestriction:         domain.RejectCodeJurisdictionRestriction,
	reject.CodeWashTradePrevention:             domain.RejectCodeWashTradePrevention,
	reject.CodeSelfMatchPrevention:             domain.RejectCodeSelfMatchPrevention,
	reject.CodeShortSaleRestriction:            domain.RejectCodeShortSaleRestriction,
	reject.CodeRiskConfigurationMissing:        domain.RejectCodeRiskConfigurationMissing,
	reject.CodeReferenceDataUnavailable:        domain.RejectCodeReferenceDataUnavailable,
	reject.CodeOrderValueCalculationFailed:     domain.RejectCodeOrderValueCalculationFailed,
	reject.CodeSystemUnavailable:               domain.RejectCodeSystemUnavailable,
	reject.CodeMarkPriceUnavailable:            domain.RejectCodeMarkPriceUnavailable,
	reject.CodeAccountAdjustmentBoundsExceeded: domain.RejectCodeAccountAdjustmentBoundsExceeded,
	reject.CodeArithmeticOverflow:              domain.RejectCodeArithmeticOverflow,
	reject.CodeCustom:                          domain.RejectCodeCustom,
	reject.CodeOther:                           domain.RejectCodeOther,
}

var rejectCodesByName = func() map[string]reject.Code {
	reverse := make(map[string]reject.Code, len(rejectCodeNames))
	for code, name := range rejectCodeNames {
		reverse[name] = code
	}
	return reverse
}()
