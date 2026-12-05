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

package relational

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"strings"
)

func (rt *restoreTx) restoreAlerts(ctx context.Context, entries []backup.ActionableAlert) error {
	seen := make(map[string]bool, len(entries))
	for _, a := range entries {
		if err := domain.ValidateExternalID(a.ID); err != nil {
			return err
		}
		if seen[a.ID] || strings.TrimSpace(a.Type) == "" || a.At.IsZero() || !json.Valid(a.Payload) {
			return fmt.Errorf("store: invalid archived alert: %w", domain.ErrInvalid)
		}
		seen[a.ID] = true
		if err := domain.ValidateSource(a.Source); err != nil {
			return err
		}
		exists, err := rowExists(ctx, rt.tx, `SELECT 1 FROM actionable_alert WHERE external_id=?`, a.ID)
		if err != nil {
			return err
		}
		if rt.skipMachine(backup.SectionActivityHistory, exists) {
			continue
		}
		if _, err := rt.tx.ExecContext(ctx, `INSERT INTO actionable_alert(external_id,type,at,source,payload) VALUES(?,?,?,?,?)
 ON CONFLICT(external_id) DO UPDATE SET type=excluded.type,at=excluded.at,source=excluded.source,payload=excluded.payload`, a.ID, a.Type, TimeString(a.At), a.Source, string(a.Payload)); err != nil {
			return err
		}
		for _, table := range []string{"alert_read_state", "alert_delivery"} {
			if _, err := rt.tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE alert_id=(SELECT id FROM actionable_alert WHERE external_id=?)`, a.ID); err != nil {
				return err
			}
		}
		for principal, read := range a.ReadStates {
			if strings.TrimSpace(principal) == "" {
				return fmt.Errorf("store: archived alert has no principal: %w", domain.ErrInvalid)
			}
			if _, err := rt.tx.ExecContext(ctx, `INSERT INTO alert_read_state(alert_id,principal,is_read) SELECT id,?,? FROM actionable_alert WHERE external_id=?`, principal, read, a.ID); err != nil {
				return err
			}
		}
		for channel, failed := range a.Deliveries {
			if strings.TrimSpace(channel) == "" {
				return fmt.Errorf("store: archived alert has no channel: %w", domain.ErrInvalid)
			}
			if _, err := rt.tx.ExecContext(ctx, `INSERT INTO alert_delivery(alert_id,channel,failed) SELECT id,?,? FROM actionable_alert WHERE external_id=?`, channel, failed, a.ID); err != nil {
				return err
			}
		}
		rt.summary.AddApplied(backup.SectionActivityHistory, 1)
	}
	return nil
}

func (rt *restoreTx) pruneAlerts(ctx context.Context, entries []backup.ActionableAlert) error {
	keep := make(map[string]bool, len(entries))
	for _, a := range entries {
		keep[a.ID] = true
	}
	rows, err := rt.tx.QueryContext(ctx, `SELECT external_id FROM actionable_alert`)
	if err != nil {
		return err
	}
	var remove []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return errors.Join(err, rows.Close())
		}
		if !keep[id] {
			remove = append(remove, id)
		}
	}
	if err := rows.Err(); err != nil {
		return errors.Join(err, rows.Close())
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, id := range remove {
		if _, err := rt.tx.ExecContext(ctx, `DELETE FROM actionable_alert WHERE external_id=?`, id); err != nil {
			return err
		}
	}
	return nil
}
