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

INSERT INTO realm (external_id, code) VALUES (X'01', 'default');

INSERT INTO source_kind (id, code) VALUES (2, 'api');
INSERT INTO order_event_type (id, code) VALUES (1, 'submitted'), (7, 'fill');
INSERT INTO order_side (id, code) VALUES (1, 'buy');
INSERT INTO order_amount_kind (id, code) VALUES (1, 'quantity');
INSERT INTO order_status (id, code) VALUES (6, 'filled');
INSERT INTO adjustment_status (id, code) VALUES (1, 'accepted');
INSERT INTO adjustment_type (id, code) VALUES (2, 'deposit');
INSERT INTO audit_action (id, code) VALUES (8, 'block');
INSERT INTO attestation_alg (id, code) VALUES (1, 'ed25519');
INSERT INTO attestation_request_type (id, code) VALUES (1, 'order');
INSERT INTO attestation_mode (id, code) VALUES (1, 'signed');

INSERT INTO asset_class (id, code, title, notes) VALUES (5, 'equity', 'Equity', 'listed');
INSERT INTO asset (id, code, title, class_id) VALUES
    (11, 'AAPL', 'Apple', 5),
    (12, 'USD', 'Dollar', NULL);
INSERT INTO principal (id, code, title) VALUES (15, 'operator', 'Operator');
INSERT INTO account_group (id, code, title, currency_asset_id, notes, blocked, block_reason)
    VALUES (17, 'desk', 'Desk', 12, 'first desk', 1, 'limit breach');
INSERT INTO account
    (id, code, title, group_id, currency_asset_id, pnl, pnl_halt_reason, notes,
     blocked, block_reason, block_policy, block_code, block_details)
VALUES
    (21, 'acc-1', 'Account 1', 17, 12, '-12.50', '', 'main', 0, '', '', '', ''),
    (22, 'acc-2', '', NULL, NULL, NULL, 'missing price', '', 1, 'loss', 'pnl', 'bound', 'lower');
INSERT INTO balance
    (account_id, asset_id, available, held, incoming, average_entry_price,
     realized_pnl, realized_pnl_halt_reason, updated_at)
VALUES
    (21, 11, '10.50', '2', '0.10', '101.250', '7.00', '', '2026-10-27T10:00:00Z'),
    (22, 12, '-3', '0', '0', '', NULL, 'missing price', '2026-10-27T10:00:01Z');

INSERT INTO limit_rate (id, scope, account_id, asset_id, max_orders, window) VALUES
    (31, 'broker', NULL, NULL, 100, '1s'),
    (33, 'account_asset', 21, 11, 5, '1m0s');
INSERT INTO limit_order_size (id, scope, account_id, asset_id, max_quantity, max_notional) VALUES
    (31, 'broker', NULL, NULL, '1000', NULL),
    (33, 'account_asset', 21, 11, '10.0', '5000');
INSERT INTO limit_spot_funds_pnl_bound
    (id, scope, account_id, account_group_id, currency_asset_id, lower_bound, upper_bound)
VALUES
    (31, 'global', NULL, NULL, 12, '-1000', NULL),
    (33, 'account_group', NULL, 17, 12, NULL, '500.0'),
    (35, 'account', 21, NULL, 12, '-10', '10');

INSERT INTO adjustment
    (id, external_id, account_id, asset_id, principal_id, at, source_id, status_id,
     type_id, request, outcome)
VALUES
    (41, X'41', 21, 11, 15, '2026-10-27T10:00:02Z', 2, 1, 2, '{"amount":"1"}', '{}');
INSERT INTO order_record
    (id, external_id, account_id, base_asset_id, quote_asset_id, principal_id, at,
     source_id, side_id, amount_kind_id, amount_value, leaves_quantity,
     reserved_quantity, price, status_id, drop_copy, lock)
VALUES
    (51, X'51', 21, 11, 12, 15, '2026-10-27T10:00:03Z', 2, 1, 1, '3.0', '0', '0.00',
     '101.5', 6, 1, X'00FF');
INSERT INTO signing_key (id, key_id, alg, private_key, public_key, created_at, active)
    VALUES (61, 'key-1', 'ed25519', X'0102', X'0304', '2026-10-27T10:00:00Z', 1);
INSERT INTO order_event
    (id, external_id, order_id, principal_id, at, type_id, source_id, payload)
VALUES
    (71, X'71', 51, 15, '2026-10-27T10:00:03Z', 1, 2, '{"a":1}'),
    (72, X'72', 51, NULL, '2026-10-27T10:00:04Z', 7, 2, '{}');
INSERT INTO event_attestation
    (event_id, signed_envelope, signing_key_id, alg_id, request_type_id, mode_id, issued_at)
VALUES (71, 'envelope', 61, 1, 1, 1, '2026-10-27T10:00:03Z');
INSERT INTO execution_report (id, external_id, order_id, at)
    VALUES (81, X'81', 51, '2026-10-27T10:00:04Z');
INSERT INTO execution_report_event (report_id, event_id) VALUES (81, 72);
INSERT INTO trade
    (id, external_id, order_id, account_id, base_asset_id, quote_asset_id,
     principal_id, at, source_id, side_id, quantity, price, lock_price,
     commission_amount, commission_currency)
VALUES
    (91, X'91', 51, 21, 11, 12, 15, '2026-10-27T10:00:04Z', 2, 1, '3.0', '101.25',
     '101.5', '-0.10', 'USD');
INSERT INTO audit
    (id, external_id, account_code, account_title, asset_code, group_code,
     actor_code, actor_title, at, action_id, source_id, detail, detail_code,
     detail_params, detail_fields, order_id, verdict, reject_code)
VALUES
    (101, X'A1', 'acc-1', 'Account 1', 'AAPL', 'desk', 'operator', 'Operator',
     '2026-10-27T10:00:05Z', 8, 2, 'blocked', 'block', '{"a":"1"}', '[1]', '51',
     'reject', 'bound');

INSERT INTO market_data_instance (id, external_id, provider, label, credentials, enabled)
    VALUES (111, X'B1', 'alpaca', 'Feed', X'7B7D', 1);
INSERT INTO market_data_instrument
    (id, instance_id, external_symbol, base_asset_id, quote_asset_id, enabled, manual_price)
VALUES (121, 111, 'AAPL', 11, 12, 1, '100.0');
INSERT INTO trading_connection
    (id, external_id, provider, label, mode, venue_identity, credentials, enabled,
     fee_account_id)
VALUES (131, X'C1', 'alpaca', 'Paper', 'paper', 'venue-1', X'7B7D', 1, 21);
INSERT INTO trading_instrument
    (id, connection_id, external_symbol, base_asset_id, quote_asset_id, enabled)
VALUES (141, 131, 'AAPL', 11, 12, 1);
INSERT INTO trading_access (id, account_id, account_group_id, connection_id, venue_account) VALUES
    (151, 21, NULL, 131, 'sub-1'),
    (153, NULL, 17, 131, '');
INSERT INTO venue_order
    (order_id, connection_id, venue_account, route, client_order_id, send_attempted,
     venue_order_id, created_at)
VALUES (51, 131, 'sub-1', 'SMART', 'client-1', 1, 'venue-order-1', '2026-10-27T10:00:03Z');

INSERT INTO secret_state (singleton, key_verifier, sealed_at, vacuumed_at)
    VALUES (1, X'05', '2026-10-27T10:00:06Z', NULL);
INSERT INTO setting (key, value) VALUES ('mode', 'multi');
INSERT INTO mcp_access (command, enabled) VALUES ('submit_order', 0);
