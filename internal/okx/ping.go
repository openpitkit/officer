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

package okx

import (
	"context"
	"time"

	"go.openpit.dev/officer/internal/vendorhttp"
)

// StreamWriter is the write surface PingLoop needs on an OKX stream.
type StreamWriter interface {
	Write(ctx context.Context, payload []byte) error
}

// PingLoop sends text pings until cancellation or the first write error.
// A non-positive interval disables pings. Write errors are reported without
// blocking.
func PingLoop(
	ctx context.Context,
	conn StreamWriter,
	interval time.Duration,
	errs chan<- error,
) {
	vendorhttp.PingLoop(ctx, interval, func(ctx context.Context) error {
		return conn.Write(ctx, []byte("ping"))
	}, errs)
}
