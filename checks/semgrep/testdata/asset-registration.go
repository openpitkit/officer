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

package fixture

func (n *localNode) operatorWrite() error {
	// ruleid: explicit-asset-registration
	n.ensureAccountAndAssetsRegisteredExclusive(ctx, id, policy, op, caller, asset)
	// ruleid: explicit-asset-registration
	n.ensureAccountAndAssetsRegistered(ctx, id, policy, op, caller, assets...)
	// ruleid: explicit-asset-registration
	n.publishMissingAsset(ctx, code, op, caller, reason)
	// ruleid: explicit-asset-registration
	n.registerRequestedAssets(ctx, []string{asset}, op, caller)
	// ruleid: explicit-asset-registration
	n.realm.CreateAsset(ctx, asset)
	// ruleid: explicit-asset-registration
	service.ApplyAdjustment(ctx, account, id, req, missing, domain.MissingAssetCreate)
	// ok: explicit-asset-registration
	n.ensureAccountAndAssetsRegisteredExclusive(ctx, id, policy, op, caller)
	// ok: explicit-asset-registration
	return n.registerRequestedAssetsExclusive(ctx, policy, op, caller, base, quote)
}

func (n *localNode) submitOrder(ctx context.Context) (order, decision, error) {
	// ok: explicit-asset-registration
	n.ensureAccountAndAssetsRegisteredExclusive(ctx, id, policy, op, caller, base, quote)
}

func (n *localNode) applyExecutionReport() (result, error) {
	// ok: explicit-asset-registration
	n.ensureAccountAndAssetsRegisteredExclusive(ctx, id, policy, op, caller, assets...)
}

func (n *localNode) registerRequestedAssets() error {
	// ok: explicit-asset-registration
	n.publishMissingAsset(ctx, code, op, caller, domain.AuditDetailCreateAssetOnRequest)
}

func (n *localNode) writeWithConsent() error {
	assets, err := n.requestedAssets(ctx, policy, base, quote)
	if err != nil {
		return err
	}
	// ok: explicit-asset-registration
	return n.registerRequestedAssets(ctx, assets, op, caller)
}

func unrelatedSystemWrite() {
	// ruleid: explicit-asset-registration
	service.ApplyAdjustment(auth.ContextWithCaller(ctx, auth.SystemCaller()), account, id, req, domain.MissingAccountReject, domain.MissingAssetCreate)
	// ruleid: explicit-asset-registration
	n.requestedAssets(ctx, "create", asset)
	// ruleid: explicit-asset-registration
	n.registerRequestedAssetsExclusive(ctx, "create", op, caller, base, quote)
}

func (n *localNode) fixedPolicy() {
	const create = "create"
	const typed domain.MissingAssetPolicy = "create"
	// ruleid: explicit-asset-registration
	const converted = domain.MissingAssetPolicy("create")
	// ruleid: explicit-asset-registration
	service.ApplyAdjustment(ctx, account, id, req, missing, "create")
	// ruleid: explicit-asset-registration
	service.UpsertTradingInstrument(ctx, instrument, domain.MissingAssetPolicy("create"))
	// ruleid: explicit-asset-registration
	service.PutRateLimit(ctx, limit, write, missing, create)
	// ruleid: explicit-asset-registration
	service.SetAccountCurrency(ctx, account, currency, typed)
	service.CreateAccount(ctx, account, converted)
	// ruleid: explicit-asset-registration
	n.requestedAssets(ctx, domain.MissingAssetPolicy(string("create")), asset)
	// ruleid: explicit-asset-registration
	n.requestedAssets(ctx, domain.MissingAssetPolicy("create"), asset)
	// ruleid: explicit-asset-registration
	n.registerRequestedAssetsExclusive(ctx, create, op, caller, base, quote)
	// ruleid: explicit-asset-registration
	n.registerAdjustmentIdentities(ctx, account, asset, missing, "create", caller)
	// ruleid: explicit-asset-registration
	n.editCurrency(ctx, currencyEdit{currency: currency, missingAsset: "create", plan: plan})
	// ok: explicit-asset-registration
	n.editCurrency(ctx, currencyEdit{currency: currency, missingAsset: policy, plan: plan})
	// ok: explicit-asset-registration
	service.ApplyAdjustment(ctx, account, id, req, "create", policy)
}

func (n *localNode) submitImmediate() (result, error) {
	// ok: explicit-asset-registration
	n.ensureAccountAndAssetsRegisteredExclusive(ctx, id, policy, op, caller, base, quote)
}

func (n *localNode) recordWorkflowExecutionReport() (result, error) {
	// ok: explicit-asset-registration
	n.ensureAccountAndAssetsRegisteredExclusive(ctx, id, policy, op, caller, commission)
}

func (n *localNode) unverifiedAdjustment() error {
	// ruleid: explicit-asset-registration
	return n.registerRequestedAssets(ctx, assets, op, caller)
}

func (b *Builder) Build() (*App, error) {
	runtime, err := trading.NewRuntime(registry, realm, manager, func(ctx context.Context) error {
		// ok: explicit-asset-registration
		record, err := service.ApplyAdjustment(auth.ContextWithCaller(ctx, auth.SystemCaller()), account, id, req, domain.MissingAccountReject, domain.MissingAssetCreate)
		return err
	}, onSkipped)
}
