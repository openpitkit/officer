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

// Package signingkey validates the Ed25519 identity used for approval signing.
package signingkey

import (
	"bytes"
	"crypto/ed25519"
	"errors"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/signing"
)

// ActivePrivateKey derives the signing key only for a complete, matching pair.
func ActivePrivateKey(key domain.SigningKey) (ed25519.PrivateKey, error) {
	if !key.Active || key.KeyID == "" || key.Alg != signing.AlgEd25519 ||
		len(key.PrivateKey) != ed25519.SeedSize {
		return nil, errors.New("signing: invalid active key material")
	}
	priv := ed25519.NewKeyFromSeed(key.PrivateKey)
	if !bytes.Equal(priv[ed25519.SeedSize:], key.PublicKey) {
		return nil, errors.New("signing: active key does not match its public key")
	}
	return priv, nil
}
