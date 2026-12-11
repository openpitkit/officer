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

package trading_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/trading"
)

type unknownOrderStore struct{ trading.Store }

func (unknownOrderStore) FindVenueOrderByClientID(context.Context, domain.ExternalID, string) (domain.VenueOrder, bool, error) {
	return domain.VenueOrder{}, false, nil
}

type releaseRecorder struct {
	trading.Connector
	released chan string
}

func (c *releaseRecorder) ReleaseOrder(id string) { c.released <- id }

func TestPendingUnknownOrderReleasesConnector(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.venue.sendErr = errors.New("send timed out")
	released := make(chan string, 10)
	registry := trading.NewRegistry()
	must(t, registry.Register(trading.Provider{Type: "fake", Title: "Test venue", Build: func(ctx trading.BuildContext) (trading.Connector, error) {
		c, err := f.venue.build(ctx)
		return &releaseRecorder{Connector: c, released: released}, err
	}}))
	r, err := trading.NewRuntime(registry, unknownOrderStore{f.st}, nil, f.sink, f.adjustmentSink, f.feeSkipSink, f.blockSink, slog.New(slog.NewJSONHandler(f.logs, nil)))
	must(t, err)
	must(t, r.Start(testCtx))
	t.Cleanup(r.Stop)
	order := f.submit("1")
	link, err := r.Send(testCtx, order.ExternalID, f.dest)
	if !errors.Is(err, domain.ErrUpstream) {
		t.Fatalf("send=%v", err)
	}
	if id := <-released; id != link.ClientOrderID {
		t.Fatalf("released=%s", id)
	}
}
