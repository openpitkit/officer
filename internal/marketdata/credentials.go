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

package marketdata

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

// Stored settings use encoding/json's case-insensitive field matching.
func decodeProviderSettings[T any](raw string, out *T) error {
	return json.Unmarshal([]byte(raw), out)
}

func checkSettingNames(raw json.RawMessage, typ reflect.Type) error {
	if typ.Kind() != reflect.Struct && typ.Kind() != reflect.Map {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	for name, value := range fields {
		var child reflect.Type
		if typ.Kind() == reflect.Map {
			child = typ.Elem()
		} else {
			for other := range fields {
				if other != name && strings.EqualFold(other, name) {
					return fmt.Errorf("duplicate setting names %q and %q", name, other)
				}
			}
			for i := range typ.NumField() {
				field := typ.Field(i)
				key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
				if strings.EqualFold(key, name) {
					child = field.Type
					break
				}
			}
			if child == nil {
				return fmt.Errorf("unknown field %q", name)
			}
		}
		if err := checkSettingNames(value, child); err != nil {
			return err
		}
	}
	return nil
}
