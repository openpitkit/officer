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

func (n *localNode) requestWrites(ctx context.Context) {
	// ok: identity-write-context
	n.realm.CreateAccount(ctx, account)
	// ruleid: identity-write-context
	n.realm.UpdateAccount(ctx, old, account)
	// ruleid: identity-write-context
	n.realm.CreateGroup(ctx, group)
	// ruleid: identity-write-context
	n.realm.UpdateGroup(ctx, old, group)
	// ruleid: identity-write-context
	n.realm.CreateAsset(ctx, asset)
	// ruleid: identity-write-context
	n.realm.UpdateAsset(ctx, old, asset)
	// ruleid: identity-write-context
	n.realm.SetAccountBlocked(ctx, code, true, reason)
	// ruleid: identity-write-context
	n.realm.SetAccountNotes(ctx, code, notes)
	// ruleid: identity-write-context
	n.realm.SetGroupNotes(ctx, code, notes)
	// ruleid: identity-write-context
	n.realm.SetAccountFutureField(ctx, code, value)
}

func (n *localNode) conditionalDetach(ctx context.Context) {
	if created {
		ctx = context.WithoutCancel(ctx)
	}
	// ruleid: identity-write-context
	n.realm.SetGroupNotes(ctx, code, notes)
}

func (n *localNode) requestAlias(ctx context.Context) {
	realm := n.realm
	// ruleid: identity-write-context
	realm.UpdateAccount(ctx, old, account)
}

func (n *localNode) assignedRequestAlias(ctx context.Context) {
	var realm store.RealmStore
	realm = n.realm
	// ruleid: identity-write-context
	realm.SetAccountNotes(ctx, code, notes)
}

func requestRealmParameter(ctx context.Context, realm store.RealmStore) {
	// ruleid: identity-write-context
	realm.SetAccountNotes(ctx, code, notes)
}

func detachedRealmParameter(ctx context.Context, realm store.RealmStore) {
	ctx = context.WithoutCancel(ctx)
	// ok: identity-write-context
	realm.SetAccountNotes(ctx, code, notes)
}

func (n *localNode) branchAssignedRequestAlias(ctx context.Context) {
	var realm store.RealmStore
	if accepted {
		realm = n.realm
	}
	// ruleid: identity-write-context
	realm.SetAccountNotes(ctx, code, notes)
}

func (n *localNode) directDetach(ctx context.Context) {
	// ok: identity-write-context
	n.realm.CreateGroup(context.WithoutCancel(ctx), group)
}

func (n *localNode) detachedVariable(ctx context.Context) {
	durable := context.WithoutCancel(ctx)
	// ok: identity-write-context
	n.realm.UpdateGroup(durable, old, group)
	if rollback {
		// ok: identity-write-context
		n.realm.UpdateGroup(durable, group.Code, previous)
	}
}

func (n *localNode) reassignedContext(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	// ok: identity-write-context
	n.realm.CreateAsset(ctx, asset)
}

func (n *localNode) detachedAlias(ctx context.Context) {
	realm := n.realm
	durable := context.WithoutCancel(ctx)
	// ok: identity-write-context
	realm.SetAccountNotes(durable, code, notes)
}

func (n *localNode) detachInsideBranch(ctx context.Context) {
	if accepted {
		ctx = context.WithoutCancel(ctx)
		// ok: identity-write-context
		n.realm.CreateGroup(ctx, group)
	}
}

func (n *localNode) otherRecords(ctx context.Context) {
	// ok: identity-write-context
	n.realm.CreateAssetClass(ctx, class)
	// ok: identity-write-context
	n.realm.SetSetting(ctx, key, value)
}
