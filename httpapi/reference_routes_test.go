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

package httpapi

import (
	"net/http"
	"slices"
	"testing"

	"go.openpit.dev/officer/framework/backend"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
)

func TestPublicSigningKeyRoutesExposeOnlyTwoReads(t *testing.T) {
	registry := &httpx.RouteRegistry{}
	RegisterPublicSigningKeyRoutes(registry, nil)
	var paths []string
	for _, route := range registry.Routes() {
		if route.Method != http.MethodGet {
			t.Fatalf("public key route %q uses %s", route.ID, route.Method)
		}
		paths = append(paths, route.Pattern)
	}
	if !slices.Equal(paths, []string{"/signing/keys/active/public", "/signing/keys/{keyId}/public"}) {
		t.Fatalf("public key routes = %v", paths)
	}
}

func TestApprovalSubmitRegistrarExposesOnlySubmission(t *testing.T) {
	registry := &httpx.RouteRegistry{}
	RegisterApprovalSubmitRoute(registry, nil)
	routes := registry.Routes()
	if len(routes) != 1 || routes[0].Pattern != "/orders/submit" ||
		routes[0].Method != http.MethodPost || routes[0].ID != "orders.submit.post" {
		t.Fatal("expected the single order submission route")
	}
}

func TestReferenceRoutesExcludeRuntimeAndListSurfaces(t *testing.T) {
	registry := &httpx.RouteRegistry{}
	RegisterReferenceRoutes(registry, nil)
	want := []string{
		"assets.create.post", "assets.update.put", "assets.delete.delete",
		"asset_classes.create.post", "asset_classes.update.put", "asset_classes.delete.delete",
		"accounts.create.post", "accounts.get", "accounts.update.put", "accounts.block.post",
		"accounts.unblock.post", "accounts.status.put", "accounts.delete", "accounts.group.put", "accounts.currency.put", "accounts.notes.put",
		"groups.create.post", "groups.default.currency.put", "groups.get", "groups.update.put",
		"groups.currency.put", "groups.notes.put", "groups.block.post", "groups.unblock.post", "groups.delete",
	}
	var got []string
	for _, route := range registry.Routes() {
		got = append(got, route.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("reference route surface = %v; want %v", got, want)
	}
	RegisterListRoutes(registry, nil)
	if len(registry.Routes()) != len(want)+11 {
		t.Fatal("reference registration changed existing list routes")
	}
}

func TestRouteSubsetsWithNilService(t *testing.T) {
	subsets := []struct {
		name     string
		register func(*httpx.RouteRegistry, backend.ControlPlane)
		want     []string
	}{
		{
			name:     "orders",
			register: RegisterOrderRoutes,
			want: []string{
				"orders.check.post",
				"orders.get",
				"orders.events.reproduction.get",
				"orders.execution-reports.post",
				"orders.confirm.post",
				"orders.cancel.post",
			},
		},
		{
			name:     "order-review",
			register: RegisterOrderReviewRoutes,
			want: []string{
				"orders.review.confirm.post",
				"orders.review.force.post",
				"orders.review.cancel.post",
			},
		},
		{
			name:     "limits",
			register: RegisterLimitRoutes,
			want: []string{
				"limits.duplicate-orders.get",
				"limits.duplicate-orders.put",
				"limits.rate.post",
				"limits.rate.put",
				"limits.order-size.post",
				"limits.order-size.put",
				"limits.position.post",
				"limits.position.put",
				"limits.spot-funds-pnl-bounds.post",
				"limits.spot-funds-pnl-bounds.put",
				"limits.spot-funds-unrealized-pnl-bounds.post",
				"limits.spot-funds-unrealized-pnl-bounds.put",
				"limits.spot-funds-total-pnl-bounds.post",
				"limits.spot-funds-total-pnl-bounds.put",
				"limits.spot-funds-limit-mode.get",
				"limits.spot-funds-limit-mode.put",
				"limits.delete",
			},
		},
		{
			name:     "adjustments",
			register: RegisterAdjustmentRoutes,
			want:     []string{"accounts.adjustments.apply.post"},
		},
	}
	for _, subset := range subsets {
		t.Run(subset.name, func(t *testing.T) {
			registry := &httpx.RouteRegistry{}
			subset.register(registry, nil)
			var got []string
			for _, route := range registry.Routes() {
				got = append(got, route.ID)
			}
			if !slices.Equal(got, subset.want) {
				t.Fatalf("route IDs = %v; want %v", got, subset.want)
			}
		})
	}

	registry := &httpx.RouteRegistry{}
	for _, subset := range subsets {
		subset.register(registry, nil)
	}
	if got := len(registry.Routes()); got != 27 {
		t.Fatalf("combined route count = %d; want 27", got)
	}
}
