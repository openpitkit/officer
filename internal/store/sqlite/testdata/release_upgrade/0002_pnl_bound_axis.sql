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

INSERT INTO limit_spot_funds_pnl_bound
    (id, axis, scope, account_id, account_group_id, currency_asset_id, lower_bound, upper_bound)
VALUES
    (41, 'unrealized', 'global', NULL, NULL, 12, '-50', NULL),
    (43, 'total', 'account', 21, NULL, 12, NULL, '70.0');
