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

INSERT INTO limit_rate (id, scope, account_id, asset_id, max_orders, window, mode)
    VALUES (41, 'broker', NULL, NULL, 50, '1s', 'review_with_hold');
INSERT INTO limit_order_size
    (id, scope, account_id, asset_id, max_quantity, max_notional, mode)
VALUES (41, 'broker', NULL, NULL, NULL, '900', 'review_without_hold');
INSERT INTO limit_spot_funds_pnl_bound
    (id, axis, scope, account_id, account_group_id, currency_asset_id,
     lower_bound, upper_bound, mode)
VALUES (51, 'realized', 'global', NULL, NULL, 12, '-900', NULL, 'review_with_hold');
INSERT INTO limit_position (id, scope, account_id, asset_id, max_position, mode) VALUES
    (31, 'account_asset', 21, 11, '+010.50', 'reject'),
    (33, 'account_asset', 21, 11, '0', 'review_with_hold');

INSERT INTO trade
    (id, external_id, order_id, account_id, base_asset_id, quote_asset_id, at,
     source_id, side_id, quantity, price, venue_trade_id)
VALUES (92, X'92', 51, 21, 11, 12, '2026-11-28T10:00:00Z', 2, 1, '1', '99', 'venue-trade-1');
INSERT INTO audit
    (id, external_id, at, action_id, source_id, account_identity, group_identity)
VALUES (102, X'A2', '2026-11-28T10:00:00Z', 8, 2, 21, 17);

INSERT INTO scheduler_job
    (job_id, spec, state, next_at, next_day, next_skip, completed_runs, error, revision)
VALUES ('job-1', '{}', 'ready', '2026-11-29T00:00:00Z', '2026-11-29', 0, 2, '', 3);
INSERT INTO scheduler_execution (run_id, attempt, job_id, record)
    VALUES ('run-1', 1, 'job-1', '{}');
INSERT INTO account_pnl_reset_receipt (run_id, account_id) VALUES ('run-1', 21);
INSERT INTO actionable_alert (id, external_id, type, at, source, payload)
    VALUES (161, X'D1', 'order_review', '2026-11-28T10:00:00Z', 'orders', '{}');
INSERT INTO alert_read_state (alert_id, principal, is_read) VALUES (161, 'operator', 1);
INSERT INTO alert_delivery (alert_id, channel, failed) VALUES (161, 'browser', 0);
INSERT INTO trading_test_policy (connection_id, revision, rules) VALUES (131, 1, '[]');
INSERT INTO order_review (order_id, mode_id, held, connection_id, venue_account, route)
    VALUES (51, 1, 1, 131, 'sub-1', 'SMART');

INSERT INTO trading_connection
    (id, external_id, provider, label, mode, venue_identity, credentials, enabled,
     fee_account_id)
VALUES
    (132, X'C2', 'test', 'Simulator', 'paper', 'test:abcdefghijklmnopqrstuv', X'7B7D', 1, 21),
    (133, X'C3', 'test', 'Host live', 'live', 'test:bbcdefghijklmnopqrstuv', X'7B7D', 0, NULL),
    (134, X'C4', 'test', 'Host identity', 'paper', 'test:desk', X'7B7D', 0, NULL),
    (135, X'C5', 'test', 'Other prefix', 'paper', 'host:abcdefghijklmnopqrstuv', X'7B7D', 0, NULL),
    (136, X'C6', 'test', 'No policy', 'paper', 'test:cbcdefghijklmnopqrstuv', X'7B7D', 0, NULL),
    (137, X'C7', 'test', 'Long identity', 'paper', 'test:abcdefghijklmnopqrstuvw', X'7B7D', 0, NULL),
    (138, X'C8', 'venue', 'Other provider', 'paper', 'test:abcdefghijklmnopqrstuv', X'7B7D', 0, NULL),
    (139, X'C9', 'test', 'Short identity', 'paper', 'test:abcdefghijklmnopqrstu', X'7B7D', 0, NULL);
INSERT INTO trading_test_policy (connection_id, revision, rules) VALUES
    (132, 9, '[{"mask":{"baseAsset":"AAPL","quoteAsset":"USD"},"mode":"execute","priceVariant":"normal"}]'),
    (133, 1, '[]'), (134, 1, '[]'), (135, 1, '[]'), (137, 1, '[]'),
    (138, 1, '[]'), (139, 1, '[]');
INSERT INTO trading_instrument
    (id, connection_id, external_symbol, base_asset_id, quote_asset_id, enabled)
VALUES (142, 132, 'opaque', 11, 12, 1);
INSERT INTO trading_access (id, account_id, account_group_id, connection_id, venue_account)
    VALUES (154, 21, NULL, 132, '');
