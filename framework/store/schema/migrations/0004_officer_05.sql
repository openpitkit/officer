-- Copyright The Pit Project Owners. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0
--
-- Licensed under the Apache License, Version 2.0 (the "License");
-- you may not use this file except in compliance with the License.
-- You may obtain a copy of the License at
--
--     http://www.apache.org/licenses/LICENSE-2.0
--
-- Unless required by applicable law or agreed to in writing, software
-- distributed under the License is distributed on an "AS IS" BASIS,
-- WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
-- See the License for the specific language governing permissions and
-- limitations under the License.
--
-- Please see https://officer.openpit.dev and the OWNERS file for details.

-- Every account from a released database starts active, even when blocked.
ALTER TABLE account ADD COLUMN archived {{BOOL}} NOT NULL DEFAULT 0;

CREATE TABLE balance_short_proceeds (
    account_id        INTEGER NOT NULL,
    asset_id          INTEGER NOT NULL,
    currency_asset_id INTEGER NOT NULL REFERENCES asset(id) ON DELETE RESTRICT,
    amount            {{DECIMAL}} NOT NULL,
    cost_basis        {{DECIMAL}},
    PRIMARY KEY (account_id, asset_id, currency_asset_id),
    FOREIGN KEY (account_id, asset_id)
        REFERENCES balance(account_id, asset_id) ON DELETE CASCADE
);

CREATE INDEX idx_balance_short_proceeds_currency
    ON balance_short_proceeds (currency_asset_id);

-- Each position ceiling is optional and at least one is present; NULL is the
-- only unset value. SQLite cannot drop NOT NULL in place, so the released
-- table is renamed aside and rebuilt under its final name; dropping the old
-- table drops its indexes, which are then recreated.
ALTER TABLE limit_position RENAME TO limit_position_v3;

CREATE TABLE limit_position (
    id           {{PK}},
    scope        TEXT NOT NULL CHECK (scope = 'account_asset'),
    account_id   INTEGER NOT NULL REFERENCES account(id) ON DELETE CASCADE,
    asset_id     INTEGER NOT NULL REFERENCES asset(id)   ON DELETE CASCADE,
    max_position TEXT CHECK (max_position IS NULL OR max_position <> ''),
    max_short    TEXT CHECK (max_short IS NULL OR max_short <> ''),
    mode         TEXT NOT NULL DEFAULT 'reject'
                 CHECK (mode IN ('reject', 'review_without_hold', 'review_with_hold')),
    CHECK (max_position IS NOT NULL OR max_short IS NOT NULL)
);

INSERT INTO limit_position
    (id, scope, account_id, asset_id, max_position, mode)
SELECT id, scope, account_id, asset_id, max_position, mode
FROM limit_position_v3;

DROP TABLE limit_position_v3;

CREATE INDEX idx_limit_position_account ON limit_position (account_id);
CREATE INDEX idx_limit_position_asset ON limit_position (asset_id);
CREATE UNIQUE INDEX uq_limit_position ON limit_position (scope, account_id, asset_id, mode);

-- Execution replaces the released simulator; match its stored markers.
UPDATE trading_connection SET provider = 'execution'
WHERE provider = 'test' AND mode = 'paper'
    AND substr(venue_identity, 1, 5) = 'test:' AND length(venue_identity) = 27
    AND id IN (SELECT connection_id FROM trading_test_policy);
