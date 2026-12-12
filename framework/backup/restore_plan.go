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

package backup

import (
	"fmt"
	"slices"

	"go.openpit.dev/officer/framework/domain"
)

// RestorePlan contains the upgraded and scoped archive that a realm store must
// apply in one transaction. The target checks run in that same transaction.
type RestorePlan struct {
	Data              Data
	Scope             Scope
	Mode              RestoreMode
	SourceRealm       string
	CredentialForm    string
	archiveHasTrading bool
}

// PrepareRestore validates archive-wide relationships and narrows the rows to
// the requested scope before a store starts writing.
func PrepareRestore(archive Archive, opts RestoreOptions) (RestorePlan, error) {
	if err := archive.Upgrade(); err != nil {
		return RestorePlan{}, err
	}
	if err := domain.ValidateRealmID(
		domain.RealmID(archive.Manifest.Realm.Code),
	); err != nil {
		return RestorePlan{}, fmt.Errorf(
			"backup manifest.realm.code invalid: %w", err,
		)
	}
	if err := ValidateCredentialForm(archive.CredentialForm); err != nil {
		return RestorePlan{}, fmt.Errorf(
			"backup credential form %q unsupported: %w",
			archive.CredentialForm, err,
		)
	}
	mode, err := validateRestoreMode(opts.Mode)
	if err != nil {
		return RestorePlan{}, err
	}
	if err := ValidateScope(opts.Scope, "restore"); err != nil {
		return RestorePlan{}, err
	}
	scope := opts.Scope.Normalize()
	if err := ValidatePnlResetScope(archive.Data, scope); err != nil {
		return RestorePlan{}, err
	}
	if scope.Included(SectionActivityHistory) {
		archivedOrders := make(map[domain.ExternalID]bool, len(archive.Data.Orders))
		for _, rec := range archive.Data.Orders {
			archivedOrders[rec.Order.ExternalID] = true
		}
		for _, review := range archive.Data.OrderReviews {
			if review.Held == nil {
				return RestorePlan{}, fmt.Errorf("store: restore %s order review %q missing held: %w", SectionActivityHistory, review.Order, domain.ErrInvalid)
			}
			if !archivedOrders[review.Order] {
				return RestorePlan{}, fmt.Errorf("store: restore %s order review references missing order %q: %w", SectionActivityHistory, review.Order, domain.ErrInvalid)
			}
		}
	}
	// Re-narrow the archive to the restore scope so a caller may restore a subset
	// of a full archive; the archive already filtered to its own scope at export.
	data := FilterData(archive.Data, scope)
	for _, b := range data.Balances {
		if err := domain.ValidateShortProceeds(b.ShortProceeds); err != nil {
			return RestorePlan{}, fmt.Errorf("backup balance %q/%q: %w", b.Account, b.Asset, err)
		}
		for _, item := range b.ShortProceeds {
			if item.Currency == b.Asset {
				return RestorePlan{}, fmt.Errorf("backup balance %q/%q: %w", b.Account, b.Asset,
					domain.WithValidationPointer("", domain.SameProceedsAssetError()))
			}
			if err := domain.ValidateAsset(item.Currency); err != nil {
				return RestorePlan{}, fmt.Errorf("backup balance %q/%q proceeds currency %q: %w",
					b.Account, b.Asset, item.Currency, err)
			}
		}
	}
	archiveAccounts := make(map[domain.AccountID]bool, len(data.Accounts))
	for _, account := range data.Accounts {
		code := domain.AccountID(account.Code)
		if archiveAccounts[code] {
			return RestorePlan{}, fmt.Errorf("store: duplicate account %q in archive: %w", code, domain.ErrInvalid)
		}
		archiveAccounts[code] = true
	}
	for _, receipt := range data.AccountPnlResetReceipts {
		if !archiveAccounts[receipt.Account] {
			return RestorePlan{}, fmt.Errorf("reset receipt requires accounts_groups account %q in archive: %w", receipt.Account, domain.ErrInvalid)
		}
	}
	if scope.accountsNarrowed() && archiveCarriesTrading(data) {
		return RestorePlan{}, fmt.Errorf(
			"store: backup restore with an account selector cannot apply an "+
				"archive carrying trading rows; restore all accounts or remove "+
				"the account selector: %w",
			domain.ErrInvalid,
		)
	}
	if err := ValidateAccountBlocks(data.Accounts); err != nil {
		return RestorePlan{}, fmt.Errorf("backup account block invalid: %w", err)
	}

	return RestorePlan{Data: data, Scope: scope, Mode: mode, SourceRealm: archive.Manifest.Realm.Code,
		CredentialForm: archive.CredentialForm, archiveHasTrading: slices.Contains(archive.Manifest.Sections, SectionTrading)}, nil
}

func (s Scope) accountsNarrowed() bool {
	return !s.Accounts.All && (len(s.Accounts.Accounts) != 0 || len(s.Accounts.Groups) != 0)
}

// CheckTarget rejects a restore whose selection would invalidate existing
// trading data. Both facts must describe the bound realm in the write snapshot.
func (p RestorePlan) CheckTarget(hasVenueOrders, hasTradingConnections bool) error {
	if p.Scope.accountsNarrowed() && hasVenueOrders {
		return fmt.Errorf("store: backup restore with an account selector would narrow existing venue-order links; restore all accounts or remove the account selector: %w", domain.ErrInvalid)
	}
	if p.Mode != RestoreModeReplaceAll || !hasTradingConnections {
		return nil
	}
	if p.Scope.Included(SectionTrading) {
		if !p.archiveHasTrading {
			return fmt.Errorf("store: the archive carries no trading section; restoring would remove this realm's trading connections: %w", domain.ErrInvalid)
		}
		if p.Scope.accountsNarrowed() {
			return fmt.Errorf("store: narrowed replace-all restore cannot include the %q section while the target holds trading connections; restore all accounts or remove the account selector: %w", SectionTrading, domain.ErrInvalid)
		}
	} else if p.Scope.Included(SectionAccountsGroups) || p.Scope.Included(SectionActivityHistory) {
		return fmt.Errorf("store: replace-all restore of accounts or activity would invalidate trading state; include the %q section in the same restore scope: %w", SectionTrading, domain.ErrInvalid)
	}
	return nil
}

// validateRestoreMode rejects an empty or unknown restore mode with ErrInvalid.
func validateRestoreMode(mode RestoreMode) (RestoreMode, error) {
	switch mode {
	case RestoreModeReplaceAll,
		RestoreModeOverwrite,
		RestoreModeInsertMissing:
		return mode, nil
	default:
		return "", fmt.Errorf("store: unknown restore mode %q: %w", mode, domain.ErrInvalid)
	}
}

func archiveCarriesTrading(data Data) bool {
	return len(data.TradingConnections) > 0 ||
		len(data.TradingInstruments) > 0 ||
		len(data.TradingAccess) > 0 ||
		len(data.TestExecutionPolicies) > 0 ||
		len(data.VenueOrders) > 0
}
