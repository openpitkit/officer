# API notes

What a client needs beyond the endpoint reference: where the surface is mounted,
what credentials it takes, what it answers with, and the two error shapes.

## Mount points

REST is mounted at `/api/v1`. A mirror at `/app/api/v1` is reserved for the
operator panel. The two carry the same REST routes except the route manifest,
which is published only on `/api/v1`. They differ in non-release trading
confirmation (see Trading), the credential they take and the source stamped
on the audit record. `/app/api/v1` also carries the panel's own access and
build routes (see Panel access), which are not in the OpenAPI document.
Outside them, MCP over HTTP is mounted at `/mcp`, liveness
at `/healthz`, the OpenAPI document at `/api/openapi.yaml`, its docs page at
`/docs`, and the Swagger UI files under `/docs/` (`GET` only). The dashboard
answers `GET` and `HEAD` on every other path; any other standard method there
answers `404` `not_found`.

Once a non-release build has prepared its database, the access states below
apply as usual. Before that choice is ready, only the panel shell, `/healthz`,
`/docs` and its files, `/api/openapi.yaml`, and the two build routes in
[Panel access](#panel-access) answer normally, behind the same browser checks.
`/mcp` and `GET /api/v1/route-manifest.json` answer `503` `setup_required`;
every other `/api/v1` and `/app/api/v1` path answers a typed `404` `not_found`.

In `setup`, `/api/v1` and `/mcp` answer `503` `setup_required`; the panel's API
admits only its routes marked `duringSetup` (see Panel access). Liveness, the
OpenAPI document, the docs page and its files, and the dashboard still answer.
In the `open` access mode no mount takes credentials. In `token` each takes one
(see Authorization in the [configuration reference](configuration.md)):

- `/api/v1` - the API token, `Authorization: Bearer pit_api_...`;
- `/mcp` - the agent token, `Authorization: Bearer pit_officer_mcp_...`; an
  agent token issued by 0.1 or 0.2, `pit_mcp_...`, stays valid until it is
  regenerated;
- `/app/api/v1` - the panel session cookie, which signing in sets; a bearer
  token is not read there, and the cookie is not read on the other two;
- liveness, the OpenAPI document, the docs page and its files, the dashboard,
  and the public panel access routes - none.

## Discovering the surface

The OpenAPI 3.1 document describes the `/api/v1` surface, the API token
included as its `bearerAuth` scheme. It is served at
`/api/openapi.yaml` and browsable at `/docs`. It is hand-written and embedded in
the binary, and what lives outside `/api/v1` - liveness, the document itself,
the docs page, MCP over HTTP - is not in it.

`/docs` serves Swagger UI from the binary, pinned to the vendored
`swagger-ui-dist` release that `just vendor-swagger-ui` refreshes, under a
content security policy that keeps its scripts, styles and requests on
Officer's own origin. The document at `/api/openapi.yaml` is served from the
binary and needs nothing.

The route manifest, `GET /api/v1/route-manifest.json`, lists every mounted
route - the REST routes on `/api/v1` and `/app/api/v1`, the panel access routes,
MCP over HTTP, liveness, the document, the docs page and its files, and the
dashboard - with its full path and the access it requires in `token` mode
(`public`, `api`, `agent`, or `panel`), and the service's `accessMode`, the
mode in force at the request: `setup`, `open` or `token`. An entry under
`/app/api/v1` carries `duringSetup: true` when its route answers before first-run
setup completes, without credentials; Officer refuses the other routes in `setup`.
The flag does not open the corresponding `/api/v1` route. The REST
entries and the panel access routes that are not public are filtered for the
caller; the others are listed for every caller. The manifest itself requires
`api` access: in `setup` it answers `503` `setup_required`, and in `token` a
request without the API token answers `401` `unauthorized`. The public
`GET /app/api/v1/session` answers the mode without credentials.

## Media types

Control endpoints answer `application/json`. Endpoints that hand back a file -
the backup and business-CSV exports, the service-log download - answer with that
file's own media type as an attachment.

A request other than `GET`, `HEAD`, or `OPTIONS` that carries a body declares
it with one `Content-Type: application/json`, with no parameter but
`charset=utf-8`. Any other body is refused with `415` before it is read; a
request with `Content-Length: 0` needs no `Content-Type`.

## Errors

Two shapes, decided by what failed:

- A malformed request body or a request that violates the schema or a parameter
  constraint answers RFC 9457 `application/problem+json`:
  `{type, title, status, detail, errors: [{code, constraint, pointer}]}`, with
  `400` for broken syntax and `422` for a constraint violation.
- Every other error answers `application/json` with
  `{"error": {"code": "...", "message": "..."}}`.

Three browser checks refuse a request in every access mode, before its
credentials are read and before it reaches a handler, in the second shape:

- `403` `host_not_allowed` - the `Host` header names a host Officer does not
  answer to; see `PIT_OFFICER_ALLOWED_HOSTS` in the
  [configuration reference](configuration.md).
- `403` `origin_not_allowed` - a browser sent a request other than `GET`,
  `HEAD`, or `OPTIONS` from another origin. MCP over HTTP checks the origin
  on every method, `GET` included, since a `GET` there opens an event stream
  and an MCP session. A request carrying neither `Sec-Fetch-Site` nor
  `Origin` passes.
- `415` `unsupported_media_type` - a request other than `GET`, `HEAD`, or
  `OPTIONS` carries a body not declared as JSON (see Media types).

After those checks, until first-run setup completes, every `/api/v1` route
and `/mcp` answer `503` `setup_required`, in the second shape. The panel
mirror does too outside its routes marked `duringSetup`. MCP over HTTP
answers this HTTP error before any JSON-RPC. The message uses the request's
Host in place of `<host>`:

> Pit Officer is not set up yet. Open `http://<host>` in a browser on this
> computer and finish the first-run setup.

In `token` mode the credential check refuses a request next, in the second
shape. MCP over HTTP answers it as this HTTP error, before any JSON-RPC.

- `401` `unauthorized` - no credential, or one Officer does not accept: an
  unknown token, a missing or ended session. On `/api/v1` and `/mcp` it carries
  `WWW-Authenticate: Bearer realm="pit-officer"`; on `/app/api/v1` it carries
  none.
- `403` `wrong_token` - the other surface's token: the agent token on
  `/api/v1`, the API token on `/mcp`. The message names the surface the token
  belongs to.

The panel access routes (see Panel access) add their own, in the second shape:

- `401` `invalid_password` - a wrong password on sign-in, with `Retry-After`;
- `429` `too_many_attempts`, with `Retry-After` - a sign-in during the delay
  after a failed one, which doubles from 1 to 30 seconds and is shared by all
  clients; a recovery request less than a minute after the last code was
  issued, when no code is valid;
- `401` `invalid_recovery_code` - a wrong recovery code, or no valid one;
- `403` `current_password_invalid` - a wrong current password on a switch to
  `open` or a password change; the session stays signed in;
- `409` `conflict` - a route `open` mode does not serve (sign-in, both recovery
  routes, the token routes, and the password change), or a switch to the mode
  already in force;
- `409` `setup_complete` - a setup route after first-run setup completes.

`Retry-After` is the number of seconds until the next attempt is accepted.

## Panel access

The panel's own access routes are mounted only under `/app/api/v1` and are not
in the OpenAPI document. Paths below are relative to that prefix.
`GET /build`, `POST /build/database`, `GET /session`, `POST /session`, and the
two recovery routes are public; the rest take the panel session in `token`
mode. The database-choice gate serves only the two build routes before ready.

- `GET /build` - `200` `{release, phase, releaseDatabaseExists, error?}`,
  without a session, including during setup. A non-release build reports phase
  `choice`, `preparing`, `failed` or `ready`; `error` is present only in
  `failed`, and `releaseDatabaseExists` is meaningful during `choice` and
  `failed`. Once ready, the normal application reports
  `{release: false, phase: "ready", releaseDatabaseExists: false}`. A release
  build serves the same route with `release: true`, `phase: "ready"` and
  `releaseDatabaseExists: false`.
- `POST /build/database` - `{fromRelease: bool}` chooses a release snapshot
  (`true`) or an empty database (`false`); `202` with the build status while
  preparation runs. It exists only before ready in a non-release build.
  While this route exists, a choice outside `choice` and `failed` answers
  `409` `conflict`; choosing a copy
  without a release file answers `422` `validation`. Missing or null
  `fromRelease` answers a `422` problem response with constraint `required` at
  `/fromRelease`. Stop the release build before choosing a copy; see
  [Non-release builds](configuration.md#non-release-builds).
- `GET /session` - `{accessMode, setupComplete, authenticated}`;
  `setupComplete` is `false` exactly in `setup`, and `authenticated` is whether
  the request carries a live session, always `false` in `setup` and `open`.
- `POST /session` - sign in with `{password}`; sets the session cookie.
- `DELETE /session` - sign out; clears the cookie.
- `DELETE /sessions` - end every session; clears the cookie.
- `POST /session/recovery` - print a recovery code to Officer's standard error
  (see Authorization in the [configuration reference](configuration.md));
  answers `{issued, expiresAt}`, with `issued` `false` and that code's expiry
  while an earlier code is still valid.
- `POST /session/recovery/reset` - `{code, password}`: set the password with
  the code; ends every session and sets a new cookie.
- `GET /access` - `{mode, passwordSetAt, sessions}`; `passwordSetAt` is `null`
  in `open`, `sessions` the number of live sessions.
- `PUT /access/mode` - `{"mode": "token", "password": "..."}` sets the password,
  issues both tokens and sets the cookie;
  `{"mode": "open", "currentPassword": "...", "acknowledged": true}` deletes the
  password, both tokens and every session and clears the cookie.
- `PUT /access/password` - `{currentPassword, password}`; ends every other
  session.
- `GET /access/tokens/{kind}` - `{token}`, the current value; `kind` is `api`
  or `agent`.
- `POST /access/tokens/{kind}/regenerate` - `{token}`, a new value; the old one
  stops working at once.

The four setup routes take no credentials in `setup`:

- `GET /setup` - `200` `{step, encryptionDeclinedAt}`; `step` starts at
  `welcome` and is one of `welcome`, `accounts`, `encryption`, `signing` or
  `access`. `encryptionDeclinedAt` is the first refusal's time in RFC 3339 UTC,
  or `null` before one. Account mode, funds limit mode, sealing and signing
  are read through their own routes. The funds choice is stored as a policy.
  It has no separate setup bookmark.
- `PUT /setup/progress` - `{step}`, one of those five values; `204`. It saves
  a position, including the same one again, without checking step order or
  earlier decisions. Another value answers `422` `validation`.
- `PUT /setup/encryption` - `{"encryption": "none", "acknowledged": true}`;
  `204`. A repeat keeps the first refusal's time. Another encryption value or
  a false acknowledgement answers `422` `validation`; a sealed database
  answers `409` `conflict`. The master key is configured at process startup;
  a sealed database takes precedence over a stored refusal.
- `POST /setup/complete` - `{"access": "open", "acknowledged": true}` or
  `{"access": "token", "password": "..."}`; `204`. Completion requires an
  account mode choice, a stored `spot_funds_limit_mode` row (see Spot Funds
  limit mode), and either a sealed database or a recorded refusal of
  encryption; missing decisions answer `409` `conflict` with a message naming
  them. `token` sets the panel password, issues both tokens and sets the session
  cookie. The response carries no token values; the session can read them
  through `GET /access/tokens/{kind}`. Another access value, a false
  acknowledgement in `open`, or an invalid new password in
  `token` answers `422` `validation`. A non-null `password` in `open` or
  `acknowledged` in `token` answers `422` `validation`; `null` counts as absent.

After completion all four answer `409` `setup_complete`, subject to the panel
session check in `token` mode. They are panel-only, outside OpenAPI, as are the
session and access routes above.

In `setup`, `GET /build`, `GET /session` and these four routes answer without
credentials.
The other panel access routes answer `503` `setup_required`, including the
public sign-in and both recovery routes. The panel mirror also admits the
routes marked `duringSetup`: account-mode reads and choices, Spot Funds
limit-mode reads and choices, service restart,
credential-storage status, the account list, signing-key generation, import,
list and public-key reads, and signing-config reads and changes. Every other
route on the mirror answers `503` `setup_required`.

A new password - `password` in `POST /setup/complete` to `token`, in
`PUT /access/mode` to `token`, in `PUT /access/password`, and in
`POST /session/recovery/reset` - must contain 12 to 256 Unicode code points,
including a letter and a decimal digit. Whitespace, a single repeated
character and simple ascending or descending sequences are rejected.
A refusal returns `422` `validation` on `/password` with the constraint
`min_length`, `max_length`, `whitespace`, `letter`, `digit` or `sequence`.
Sign-in and current-password checks reject whitespace anywhere, even if the
password matches the stored hash. No password is trimmed.
The session cookie is `pit_officer_session`, set with
`Path=/; HttpOnly; SameSite=Strict; Max-Age=2592000`. A session ends 30 days
after sign-in or 7 days after its last request, and survives a restart.

## Account status

`PUT /accounts/{code}/status` accepts `{"status":"archived"}` or
`{"status":"active"}`. Read `account.status` in the response or in
`GET /accounts/{code}`. Both statuses also appear in the account list and
in backups. An archived account keeps its history, balances, limits and
kill-switch state. Officer excludes it from engine startup and rejects new
orders against it. Reactivation loads the retained balances and limits.
A blocked account stays blocked throughout both transitions.

Finish outstanding orders and release held and incoming balances before
archiving. Move explicit and implicit fee duties to another account. The
current and saved single-account defaults cannot be archived. Single-account
mode cannot select an archived account, including during restore.

While archived, an account cannot submit orders (including immediate and
drop-copy orders), run order checks, process execution reports, receive
balance or realized P&L adjustments, or reset P&L manually. Changing its code,
title, group or currency (including clearing it), adding or replacing its
barriers, and making it an explicit or implicit fee destination also fail
with HTTP 409. Notes, block management and removal of stored barriers remain
available. Unblocking does not reactivate an account. Scheduled P&L resets
still apply to its stored balance of realized P&L.

An operator's status change rebuilds the engine and resets rate-limit windows
for all accounts, including other accounts. An online restore that rebuilds
the engine has the same cost. An online restore that changes any active
balance's short-sale proceeds amount or cost, or clears the average entry price or P&L halt of
an open position and leaves neither, rebuilds the engine. In that case the
isolated SDK seed check before commit includes every active balance in the resulting
state. A refusal can name an untouched balance. This check covers balance
seeding only. A rebuild replaces live average prices with stored values,
including on halted open positions. A cleared P&L kill-switch block can
latch again if the breach persists. Halted P&L on another account's closed
position may resume.

A restore checks the resulting account mode,
obligations and fee duties before committing. Each actual transition of an
existing account, including during restore, emits `update_account` with detail
code `archive_account` or `reactivate_account`. Unchanged and skipped rows emit
no transition.

The protected MCP tool `set_account_status` requires its own grant. An agent
can archive an idle account only when no rate limit is stored, including on
archived accounts. Repeating `archived` is a no-op. Requesting `active` always
returns `loosening_refused` for an agent, even when already active. An agent
cannot delete an archived account. A tighten-only restore cannot reactivate
an account or change its status with rate limits present before or after
restore. A tighten-only restore cannot change active short-sale proceeds, nor
clear the average entry price or P&L halt of an open position and leave neither,
if any rate limit existed beforehand, even on an archived account. A newly added
limit alone does not trigger this refusal. A tighten-only restore cannot raise
or remove a stored `maxPosition`, nor add, raise or remove a `maxShort`.

Deleting a proceeds currency through REST returns `has_dependents` with
`balance_short_proceeds` and the number of referring rows, including archived
accounts. REST force cannot remove a currency dependency. The MCP tool
`delete_asset` always returns `loosening_refused` when called with force.

## Account and group counts

`GET /accounts` and `GET /groups` include `positionCount` on every row,
including a measured zero. Each group row also includes `accountCount`.
`GET /groups/{code}` returns the number of entries in its `accounts` array
as `group.accountCount`. Detail responses omit position counts. Write
responses omit both counts. The same distinction applies to MCP account and
group tools. Read the corresponding list to refresh the counts.

## Realized account P&L reset

The standalone host advertises `features.accountPnlReset` in `GET /account-mode`.
When installed, `POST /accounts/{code}/realized-pnl/reset` force-sets whole-account
realized P&L to zero, including halted/unset values. Positions, cost basis and
history are retained; kill switches remain latched. Missing accounts are refused.

`GET` and `PUT /account-pnl-reset-schedule` read/edit one daily all-account job.
Writes require `enabled`, `time` (HH:mm), `timezone` (IANA), `termination` and
`revision`. Termination is `{"mode":"forever"}`, `{"mode":"count","maxRuns":100}`
or `{"mode":"until","until":"2030-12-31T23:59:00Z"}`. Revision zero creates the
first job; edits retain its ID and successful-run count. Responses contain `job`
(null when absent) and `runtimeError`. Job status includes next execution and
last outcome. The last execution result reports `selected`, `applied`,
`alreadyRecorded`, `failed`, `durationMs` and `skippedReason`. A retry counts
prior durable receipts separately from new effects. After an upgrade from 0.4.0,
`last.result` retains `accounts` (entries with `account` and `error`) and
`skippedReason` until the next run. The audit includes each
successful reset and a summary even on partial failure. Recovery uses
`POST /account-pnl-reset-schedule/recover` with current `revision` and explicit
`action` (`retry` or `skip`). Agents are always refused for mutations. MCP exposes
only `get_account_pnl_reset_schedule`. Manual resets apply account scope; schedule access requires
global authority. In standalone Officer, operators can configure the schedule in
both account modes; it resets every stored account, including accounts hidden by
single-account mode. Manual resets remain scoped to the visible account.
Missed boundaries are skipped visibly. Backup/restore of reset
job progress with receipts requires `accounts_groups` in the same selected scope.
See [daily realized P&L reset](configuration.md#daily-realized-pl-reset) for
count, end, DST, receipt identity and crash semantics, and the native Go
[`scheduler` package](https://pkg.go.dev/go.openpit.dev/officer/framework/scheduler)
for the generic host contract.

## Values

Money and size values cross the wire as exact decimal strings, not as IEEE 754
floats.

A Trade's optional `venueTradeId` is the venue's identifier of the fill.
Coinbase, Kraken and Bitget connections record it. It is omitted on other
connections and whenever it is empty, and execution-report callers cannot
set it. The trade's `id` remains Officer's own public handle.

The trades CSV columns are `id`, `order_id`, `at`, `account_code`, `source`,
`principal`, `base_asset`, `quote_asset`, `side`, `quantity`, `price`,
`lock_price`, `commission_amount`, `commission_currency`, and `venue_trade_id`.
The last column is populated for Coinbase, Kraken and Bitget connections and
is empty for other connections.

The positions business CSV ends with `short_proceeds`. It contains the same
JSON array as REST (`currency`, `amount`, `costBasis`), with an empty cell when
no proceeds remain. Unknown costs stay empty strings inside that array.

Officer passes decimal input to the exact OpenPit parser. Use plain decimal
notation, up to 64 characters and up to 28 fractional digits including
trailing zeros. The digits as written, read as one integer, must not exceed
79228162514264337593543950335. Exponent notation is rejected even for zero.
The same limits apply to order amounts, prices, adjustments, limits and list
filters in REST and MCP and to restored decimal values.

A text filter takes at most 16 fragments and 4096
characters across them, the longest text Officer stores; a fragment containing
NUL is refused, and an order status list names no status twice. REST answers a
value outside these limits with `422` and code `validation`, the MCP list tools
with `validation: <message>`.

## MCP tools

The MCP server answers `initialize`, over HTTP, with
`serverInfo.name` `pit-officer` and `serverInfo.version` the Officer version: on
a release build the release tag without its leading `v` (`0.2.1` for
`v0.2.1`), and `dev` on a non-release build - a local binary or image, `edge`
or a release dry run (see [Building without Just](development.md#building-without-just)).
The engine version is the `health` tool's `node.engine.version`.

The tool catalog is served by the API and shown in the operator panel. It
records, per tool, what it does, whether it mutates state, and whether it is
implemented - a catalogued name that is not implemented is listed but not
callable.

The read-only tools, `send_paper_order` and `notify_operator` are enabled by default. Every
other tool that changes state ships disabled, stays disabled until an operator
enables it by name, and refuses the call while it is off. An operator can
disable any tool by name.

An embedding host can call `ToolRegistry.SetToolFilter` before serving to
restrict the tools visible to each session caller. The filter runs again on
every call, including calls by name without a preceding listing. Hidden tools
return the disabled-command notice. A filter cannot enable an operator-disabled
tool or grant authorization. Standalone Officer lists its full catalog.

Ordinary tool errors set `isError` and carry the message as text without
`structuredContent`. An error can include a public body only when the tool's
output schema explicitly allows it.

An error Officer reports for a tool call answers a text of the form
`<code>: <message>`, with the same code and message the REST API answers for
that error (see Errors) - including a value Officer rejects (`validation`) and
a refused trading access (`forbidden`). Two errors also list in the text the
members REST returns with them: `destination_ambiguous` its candidate
connections, as `; <connection> (<label>)`, and `has_dependents` its
dependents, as `; <kind> (<count>)`. Plain text comes back only from a check the
tool makes before it calls Officer - a required argument left empty, or an
argument the tool parses itself, except in the list tools (below) - and from
the MCP gate's own refusals: an unauthorized caller, a failed command-access
check, and a disabled command.

The two execution policy tools, `get_test_execution_policy` and
`set_test_execution_policy`, return a different tool-error shape after argument
decoding: `isError: true`, the public REST error body in `structuredContent`, and
the error's detail or message as text. Validation pointers and constraints are
preserved. Protocol errors and command-gate refusals keep their existing shapes.

The core answers a tool call that would loosen risk state - lift a block, drop
or weaken a barrier, reset a rate window - with `loosening_refused` and changes
nothing; REST and the operator panel are not affected. `delete_group` is
refused for a blocked group and for a group with a group-scoped Spot Funds P&L
bound, with or without `force`, and for any group while a rate-limit barrier is
configured, as the delete rebuilds the engine and so resets every rate window.
`delete_account`, with or without `force`, and a code change in
`update_account` are refused for a blocked account, an account in a blocked
group or in a group with a group-scoped Spot Funds P&L bound, and an account
carrying a barrier of its own, as an account recreated under the freed code
would have none of them; `delete_account` is also refused while a rate-limit
barrier is configured. `create_account` is refused, and so is
`missingAccount=create` for an account that does not exist yet in
`apply_adjustment`, `add_limit`, `submit_order` and
`submit_drop_copy_order`, as a new account starts unblocked, with no barrier
of its own and no balance or P&L history. For keyed policies, `update_limit`
returns `not_found` if the barrier or account is absent. `apply_adjustment` may
only lower the balance, held or incoming of the account's own currency, and may not
change the average entry price or
the realized P&L: another asset - a position included - an account without a
currency of its own, a delta above zero, an absolute above the field's current
value and an `averageEntryPrice` or `realizedPnl` other than the current one
are refused, and so is any `realizedPnl` while the position's P&L calculation
is halted, as it would restart it. `set_account_currency` is refused when it
would change the effective currency of an account whose realized P&L is non-zero
or halted, as the change resets that P&L. An `id` starting with `trading:` is
refused too, as that namespace is reserved for the trading runtime. Any valid
`shortProceeds` object is refused with `loosening_refused`, even for zero
or the current amount. A null field counts as absent. `delete_asset`
without `force` and a code change in
`update_asset` are refused while a rate-limit, order-size or position barrier
references the asset or a Spot Funds P&L bound is denominated in it, and `delete_asset`
with `force` is refused whatever the asset carries, as it would delete the
asset's dependent rows with it - balances, orders, trades, adjustments and
barriers among them.

`add_limit` creates a barrier at a new address. An existing key returns
`limit_exists` and leaves the barrier unchanged. A new account-tier order-size
cap must be no looser than the reject asset-tier cap it overrides. For every
policy with a rule mode, `add_limit` and `update_limit` address only the reject
barrier and refuse a `mode` argument. Review barriers are read-only for an
agent. MCP deletes no barrier. A new position barrier carries no `maxShort`: a
`maxShort` sent to `add_limit`, zero included, is refused with
`loosening_refused`: any `maxShort` replaces the check of the asset's holdings,
so in a review mode a sale that check would refuse goes to review instead.
A new account or group bound must use the currency of the bound it takes over
from and be at least as strict. The first reject order-size barrier is refused
while a rate-limit barrier is configured, as installing it rebuilds the engine
and resets every rate window.

`update_limit` changes the barrier at an existing address. A missing key returns
`not_found`. Use `add_limit` to create it. An agent's change must keep the
barrier at least as strict. A rate limit can admit no more orders, and its
window must stay the same on a broker or asset scope or be at least as long on
an account or account_asset scope. Keep every cap and bound, and keep the
currency of each P&L bound. Caps and upper bounds can only stay the same or
decrease. Lower bounds can only stay the same or increase. For `position_limit`
the call replaces the whole barrier, so an agent sends both current ceilings to
keep them. `maxPosition` can be added, kept or lowered. A stored `maxShort` can
only be kept or lowered: adding, raising or removing it is refused in every
fund-control mode. A call with neither ceiling answers `validation` before
`loosening_refused`.
`update_limit` with policy `spot_funds_limit_mode` accepts `enforce` and
`track_only` as arguments. It refuses a switch down to `track_only` with
`loosening_refused` and either review value with `validation`. Set the
review values through REST or the panel.
Trading and market data may only be narrowed: `grant_trading_access`,
`create_trading_connection`,
`set_trading_instrument`, `delete_trading_instrument`,
`set_trading_fee_account` and `clear_trading_fee_account` are always refused,
as are an enable through `set_trading_connection_enabled` or
`set_market_data_instrument`, a credential change through
`update_trading_connection`, which restarts the trading runtime, and a
`revoke_trading_access` after which no account can send through a connection
with no fee account on a provider with unlinked fees while exactly one could
before, as the connection's venue fees would then be skipped instead of
debited; any other revoke, a disable and a label-only update pass.

### Quotes by connection

The standalone `list_market_data_quotes` tool reads each configured instrument
and its applied synthetic inverse, optionally filtered by
`pair: {baseAsset, quoteAsset}`. Each row identifies the connection, symbol
and pair. A `fresh` or `stale` row carries the available decimal price fields,
source and receipt timestamps, and source age in milliseconds. Disabled and
unquoted instruments have no prices. `manual` identifies BYO data and
`derived` identifies an inverse. The engine excludes stale quotes from order
pricing. For a specific order, `check_order` reports the settlement price the
engine would lock, if any. With no enabled source the call returns
`market_data_not_configured`. An unconfigured pair returns `not_found`.
Operators are responsible for permission to provide their feeds to agents.

### List tools

`list_orders`, `list_trades`, `list_balances`, `list_accounts` and `list_groups` are read-only
and enabled by default. Each returns one page of the rows the matching REST
list returns, under the same key with the total:
`{"orders": [...], "total": N}`, and likewise `trades`, `balances`, `accounts` and
`groups`.

`list_balances` takes `account` and `asset` text matcher objects and the
same `limit`/`page` defaults and caps as the other list tools. It applies
the backend's account restriction. A matcher anchored at both ends with
one nonempty fragment explicitly names an account. In single-account mode,
naming a different account returns `validation` and omits the requested
code from the message. Other matchers search within the caller's scope.
The Positions rows include held-only, proceeds-only and
realized-P&L-only rows. Filter by exact `group`, decimal ranges `available`,
`held`, `incoming`, denominated ranges `averageEntryPrice` and `realizedPnl`
(`currency` and `range`), and the `updatedAt` time range.
`includeUnsetRealizedPnl` and `includeHaltedRealizedPnl` require a P&L
currency. Sort by account, asset, available, held, incoming, realizedPnl
or updatedAt. Its output uses the REST balance row,
including the request-time position valuation described below.

### Balance valuation

`accountArchived` reports whether the account is archived and takes no adjustments.

`GET /balances` and MCP `list_balances` return exactly one of
`unrealizedPnl` and `unrealizedPnlHaltReason` for every served position row:
one with an `averageEntryPrice`, a nonempty `realizedPnlHaltReason`, or a
short in the account-currency asset holding foreign proceeds.
Both fields are absent on other balances. Unrealized P&L is an exact decimal
in `accountCurrency`, computed by the SDK rule at request time from
`available + held`, the average entry price and engine-resolved marks. A short
adds its counted foreign proceeds as `amount * rate - cost`. A short counts
its foreign proceeds when it has an average, is in the account-currency asset,
or its realized halt is not `missing_cost_basis`. A missing average of the
account-currency asset reads as one.
Expired quotes are accepted; a direct mark precedes a reciprocal reverse
mark, without conversion through a third currency. The account-currency
asset prices at one without a quote. A flat position is `"0"` even when
currency, quote and cost basis are missing. A realized halt's reason is not
copied into the unrealized halt; which proceeds count is described above.

A halt is not zero. `missing_account_currency` asks the operator to set the
account's effective currency; `missing_fx` asks for a direct or reverse mark
against it; `unrealizedPnlMissingQuotes` names the missing assets in row order,
including proceeds currencies. It appears only with `missing_fx`.
`missing_cost_basis` asks for the missing average entry price or proceeds cost;
`arithmetic_overflow` asks for correction of values outside the SDK decimal
range. Their priority is arithmetic overflow, missing account currency,
missing FX, missing cost basis. A quote-service failure fails the request.

After restoring quotes, use adjustments to restore all lost average entry prices
and short proceeds costs, then halted position realized P&L. Reset halted account
realized P&L next and unblock the account last if the stop blocked it.

This is a snapshot: a later order may use a newer quote. `updatedAt` remains
the holdings timestamp. The values are never stored or exported in business
CSV and cannot be sorted or filtered. The realized-P&L PUT response
omits both unrealized fields. Like GET and MCP, it includes `shortProceeds`,
an array ordered by unique currency code or `[]` when empty. Each entry holds
a `currency`, its strictly positive `amount` as stored and `costBasis`: the
signed cost of the whole amount in account currency. It is always present,
empty when unknown; `"0"` is a known zero. These proceeds are
separate from free money and cannot be sorted or filtered.

### Other list filters

`list_orders`, `list_trades`, `list_accounts` and `list_groups` take the filters
the REST lists apply and check them with the
core list-filter rules, the limits under Values included. Each tool's
description names its filters and, for tools that support sorting, its sort
columns.
REST checks the same values in its own query parser, so its spellings differ -
an omitted argument here stands for REST's `all` - and so do its 422 texts.
The JSON shapes:

- text match: `{fragments, anchorStart, anchorEnd}`;
- count, decimal and time ranges:
  `{min, max, equal, notEqual, minExclusive, maxExclusive}`, decimals as exact
  decimal strings and times as RFC 3339; a time range has no `equal` or
  `notEqual`;
- sort: `{column, descending}`.

The trading-connection filter is
`venue: {"mode": "any" | "none" | "connection", "connection": "<id>"}`: rows
through at least one connection, through none, or through the named one
(`connection` goes with that mode only). The link it reads is an order's own
venue link, the venue link of a trade's order, an account's own grant or its
group's, and a group's own grant.

Paging takes `limit` (default 50, capped at 500) and a 1-based `page`; `total`
counts the matching rows before paging. On the first page `list_groups` also
returns the default group when it matches the filters, outside the limit and
the total.

A value Officer rejects answers `validation: <message>`, including the tools'
own argument checks, such as a time that is not RFC 3339 or a negative limit or
page. An argument that does not decode into its type, such as a string for
`limit`, is rejected by the MCP layer before the tool runs and comes back as a
protocol error, not as a tool result.

### Control-plane tools

These tools map to the following REST operations:

- `create_account`, `update_account`, `delete_account`: `POST /accounts`,
  `PUT /accounts/{code}`, `DELETE /accounts/{code}`;
- `arm_killswitch`: `POST /accounts/{code}/block` with `missingAccount=reject`.
  An account with its own block is unchanged, including its reason and source;
  no audit is added. An account blocked only by its group receives its own block
  and an audit row, which remain after the group is unblocked. An operator can
  still replace the reason, except on a block the engine set with a typed
  cause, such as `pnl_kill_switch_triggered`: that answers `409 conflict` until
  the account is unblocked.
  It immediately blocks an existing account, accepts an optional `reason` and
  returns the stored account. The block refuses every new order, including one
  that reduces a position. Orders already sent stay at the venue and can still
  fill: cancel them there. Only an operator can unblock the account. Read its
  status with `get_account_state`.
- `set_account_currency`: `PUT /accounts/{code}/currency`;
- `set_account_status`: `PUT /accounts/{code}/status`;
- `get_account_pnl_reset_schedule`: `GET /account-pnl-reset-schedule`;
- `apply_adjustment`: `POST /accounts/{code}/adjustments`;
- `create_asset`, `update_asset`, `delete_asset`: `POST /assets`,
  `PUT /assets/{code}`, `DELETE /assets/{code}`;
- `create_group`, `update_group`, `delete_group`: `POST /groups`,
  `PUT /groups/{code}`, `DELETE /groups/{code}`;
- `add_limit`: `POST /limits/rate`, `POST /limits/order-size`,
  `POST /limits/position`, `POST /limits/spot-funds-pnl-bounds`,
  `POST /limits/spot-funds-unrealized-pnl-bounds` or
  `POST /limits/spot-funds-total-pnl-bounds`, by its `policy` argument; its
  schema omits `mode` and `maxShort`;
- `update_limit`: `PUT /limits/rate`, `PUT /limits/order-size`,
  `PUT /limits/position`, `PUT /limits/spot-funds-pnl-bounds`,
  `PUT /limits/spot-funds-unrealized-pnl-bounds`,
  `PUT /limits/spot-funds-total-pnl-bounds` or
  `PUT /limits/spot-funds-limit-mode`, by its `policy` argument;
- `report_fill`: `POST /orders/{id}/execution-reports`.

For keyed barriers, `update_limit` returns `not_found` when the key is absent.
REST `PUT` creates the barrier in that case.

The mutating control-plane tools are protective and ship disabled. The path code or id
is the `account`, `asset`, `group` or `order` argument, a delete's `force` query
parameter is the `force` argument, `missingAccount` keeps its query name, and
body fields keep their REST names; `apply_adjustment` takes the whole REST body
as its `adjustment` argument. `add_limit` and `update_limit` take the fields of
the corresponding REST body as flat arguments next to `policy`, omitting the
barrier's rule mode. A field of another policy is refused with `validation`.
Only `update_limit` accepts `spot_funds_limit_mode` and its `mode` argument.
`get_limits` and `get_account_state` return the write fields and the read-only
`mode` of every rate, order-size, position and P&L-bound barrier.
A rate barrier's window is `windowMs` in integer milliseconds, as both write
tools take it, in place of the `window` duration string
they answered before. `get_limits` without an account also answers the stored
Spot Funds limit-mode row in `spotFundsLimitModes`; the row is global, so a
list narrowed to an account, `get_account_state` among them, never carries it.
The `update_*` tools replace the code and title,
`update_asset` also the asset class, as `PUT` does.

Arguments reach the core as given, and the core decides every value rule, the
single-account refusal and which accounts are visible, as for REST. A tool
answers any code its REST operation documents - most often `validation`,
`not_found`, `conflict`, `accounts_not_managed`, `has_dependents`,
`currency_change_blocked`, `terminal_order`, `venue_order_managed` or the
retryable `engine_restarting` - except that the default group `-` given as
`group` is refused with `validation`, where REST answers `reserved_group`.

Setting or clearing an archived account's currency returns HTTP 409
`conflict` with the standard error code and message. A refusal due to
economic state returns HTTP 409 `currency_change_blocked` with the currency
field, path, constraint and target.

A REST `currency_change_blocked` error also carries `reasons` when the guard
reports blocking facts. Each fact names the affected `account` and its `kind`:
`available`, `held`, `incoming`, `average_entry_price`, `realized_pnl`,
`balance_pnl_halt`, `account_pnl`, `account_pnl_halt`, `active_order`,
`short_proceeds` or `pnl_limit`. For `short_proceeds`, `asset` is the short
asset, `currency` the proceeds currency and `value` the amount. Balance facts include `asset` and exact `value`; halt facts carry
the engine's reason code in `value`. Orders include their external `order` ID
and `status`. Limits include `scope`, `axis`, `currency`, the owning `group`
where applicable, and the set `lowerBound` and `upperBound`. These facts come
from the same read that refused the operation, including every blocking member
of a group. The panel translates reason kinds and keeps decimal strings exact.

When `PUT /accounts/{code}/currency` assigns the first effective currency, an
available cash balance in that currency can remain. Any non-zero balance in
another asset, held or incoming amounts, short-sale proceeds, position
accounting state, active orders or applicable P&L limits still block the
assignment.

The account's own realized P&L, non-zero or halted, blocks no edit of an
account, group or default currency. When the edit changes the effective
currency of an account, a non-zero or halted realized P&L of that account
becomes 0 and its halt is cleared in the same operation; an unset one stays
unset. An edit that is refused, or that leaves the effective currency as it
was, resets nothing. Each reset writes a
`reset_account_pnl` audit row with the previous value and halt reason beside
the row of the currency edit. A block the account already has stays. Moving an
account between groups and deleting a group reset nothing: where they change the
effective currency of an account, `account_pnl` and `account_pnl_halt` still
block them.

The `currency` member of the three currency requests is required: an empty
string clears the currency, and an omitted or null one is refused with 422.

A tool answers the body its REST operation answers: `{"account": ...}`,
`{"asset": ...}`, `{"group": ...}`, `{"adjustment": ...}`, `{"rateLimit": ...}`,
`{"orderSizeLimit": ...}`, `{"positionLimit": ...}`,
`{"spotFundsPnlBoundsLimit": ...}`,
`{"spotFundsUnrealizedPnlBoundsLimit": ...}`,
`{"spotFundsTotalPnlBoundsLimit": ...}`, `{"mode": ...}` or the
execution-report body. A delete, which REST answers without a body, answers its
own input. An adjustment the engine rejects, such as one whose resulting balance
leaves its bounds, is recorded and answered with its `rejected` outcome, as REST
answers it. A command without an adjustment record answers `{}`, where REST
answers 204. Name registrations, their audit entries and any account blocks
reported by the engine still take effect.

A used adjustment `id` is refused with 409 `conflict` and changes no balance. A
repeat of the recorded adjustment gets `adjustment "<id>": already exists`. When
another amount or field came under that id, the message names each differing
field with the recorded and the sent value: `adjustment "div-1" is recorded with
balance delta 54.34, not delta 60.00: already exists`. The recorded adjustment
stays applied, so correct a `delta` with the difference, here `5.66`, under an id
of its own. An adjustment whose `id` another request is still applying waits for
that request and is then answered by the same rules.

`report_fill` leaves a report on a drop-copy order unattested; a report on an
ordinary order is attested, and signed unless eSign-off is set. REST's `force`
is not offered, and a present `commission` is passed as given: REST reads an
all-empty commission as none, the core refuses it.

## Duplicate orders

The check applies to all accounts and is off until configured. Read it with
`GET /limits/duplicate-orders`. REST `GET /accounts/{code}` and MCP
`get_account_state` and `get_limits` always include the realm-wide setting
in `limits.duplicateOrders`, even when the barriers are filtered by account.

Only the operator can change it, in Policies or with
`PUT /limits/duplicate-orders`. Enabling requires `threshold` (2 to
2147483647) and `windowMs` (1 to 9223372036854), both integers.
Send only `{"enabled":false}` to disable it.

Rejection starts at attempt `threshold` and continues while at least
`threshold - 1` earlier matching attempts remain in the rolling window.
For example, `{"enabled":true,"threshold":3,"windowMs":60000}` rejects
every attempt with at least two earlier matches in the last minute.

The account, base and quote assets, side, amount kind, numeric amount and
limit price must match. Market orders match other market orders. An order
for 1 unit and one for 1.00 units match. An order for 1 unit and one for 1
unit of quote currency do not. Attempts across clients and submission modes
count together. The check counts stored submission times
after the window start and up to and including the decision time. Rejection
details record both UTC bounds, the threshold and the window in milliseconds.

Officer counts recorded submissions, including rejections, across restarts.
It records a `duplicate_order` rejection and an audit entry before reserving
any funds. Dry runs preview the decision without counting as attempts. Drop
copies record external events and neither count nor trigger this check.

## Signing keys and event verification

`GET /signing/config` returns the boolean `noESign`. Read the current setting
separately from the algorithm recorded with an event. Turning signing off
does not change past events. `GET /signing/keys` lists public metadata in
`keys`. Generating or importing a key returns `{key}` with that metadata.
It retires the previous private key in the same transaction. An order
operation already prepared with the previous key keeps that identity.

To verify a signed event, use the public key for its recorded ID from
`GET /signing/keys/{keyId}/public?format=raw-base64`. Check that the key ID
and algorithm agree across the attestation, envelope and approval. Verify
the Ed25519 signature over the exact approval bytes. An unsigned envelope
has algorithm `none`, no signature and no signing key.

`GET /orders/{id}/events/{eventId}/reproduction` preserves the recorded
attestation even when its envelope cannot be decoded or its identity differs.
In that case `reason` explains the failure and the response omits verification
material. A recorded `signed` flag alone does not establish a valid signature.

Reproduction reconstructs the attested part of the response. For an
execution report it preserves the recorded blocks and returns an empty
`outcomes` array. Per-asset balance changes are outside the attestation.
Keep the live response for reconciliation. Review confirmation and force
reproduce only the decision. Alert failures are omitted for all events.

## Order submission

Mode `immediate` books the fill at the order's own `price`. An order without
`price` in `immediate` is refused before the order is recorded, the account is
created or the engine reserves: `POST /orders/submit` answers `422` with code
`validation` and constraint `required` at pointer `/price`, the MCP tool
`submit_order` answers `validation: <message>`. The refused attempt is audited
as `approval_failed`. A market order goes in `hold`, and its fill arrives as an
execution report. This is an incompatible REST and MCP change in 0.1: before
it, a market order in `immediate` settled at the engine's reservation lock
price.

Officer checks a market buy given as a quantity, and reserves the money for it,
at the mark price plus 15%, or at the ask if the ask is higher. An account that
can pay the market price but not that one lacks funds, and the funds mode decides
the order; a limit order needs the money for its own price.

Call `POST /orders/{id}/cancel` and the MCP `cancel` tool only after the venue
has confirmed the cancellation. Officer sends nothing to the venue and releases
the reserve at once: while the order still trades there, the same money can pay
for another one.

[What Officer does not know](limitations.md) lists what no check covers.

## Order review

When a submission returns `verdict: review`, `reviews` contains the rule marks
and their `mode`. The order waits in `awaiting_review` without being sent.
Funds are held if and only if the review has at least one mark and every mark
is `review_with_hold`; any
`review_without_hold` mark means nothing is held. `review.held` on
`GET /orders/{id}` reports the actual hold. Local submit records the decision
without sending to a venue. With send-paper/send-live, Officer attempts venue
delivery on acceptance, including after operator approval of a waiting order.

Check returns `verdict` (`accept`, `review` or `reject`) and any marks.
`passed` is true on accept and review. `held` is true only when this review
would hold funds on a permitted submission with the same risk result. The check
creates no order and reserves nothing. Submission runs its own risk check.

A reservation has one settlement price in the Spot Funds policy group.
Officer uses that price for the order's `displayPrice` and reports it as
`wouldDisplayPrice` on a successful check that would reserve funds. A review
without a hold has no lock price. A missing or duplicate price in a reservation
is an error. Prices from other policy groups cannot replace it.
A disabled or unauthorized MCP `submit_order` creates no order.

`GET /orders/{id}` includes `review` only while waiting: `held`, `marks`, the last
failed confirmation (`lastConfirm`, or null), and the stored trading
`destination` (or null for a gateway order). A gateway polls this endpoint
after a review verdict. A `pre_trade_accepted` event attested as `review_confirm`
or `review_force` means approved to send (`committed` in hold mode, `filled` or
`partially_filled` in immediate mode); `cancelled` means do not send.

`POST /orders/{id}/review/confirm` has no body and returns the order, a signed
`decision` (`accept` or `reject`) and `venueSend` only for an accepted trading
order. A rejection is HTTP 200 and leaves the order waiting; retry uses the
same endpoint. A trading pre-check can return 409 for a disabled connection or
instrument or stopped runtime, 403 for an unbound connection or different venue
account, or 404 for a missing instrument mapping while the order keeps waiting.
Every documented error except 500 occurs before the decision and leaves the
order unchanged. After a 500 the decision may already be recorded; check
`GET /orders/{id}` for its state before retrying.
Every confirmation runs pre-trade again and spends rate-limit
units again. `POST /orders/{id}/review/cancel`, also without a body, returns
the cancelled order and its signed attestation, releasing a held review's hold.
Every event attestation of an order carries the order's original submit mode
(`hold` or `immediate`); execution-report attestations signed by Officer 0.3.1
and earlier carry `immediate` whatever the order's mode.
Execution reports and the ordinary `/confirm` and `/cancel` shortcuts refuse
waiting orders with 409
`conflict`. MCP shows review status only; it cannot confirm, retry, force or cancel.

`POST /orders/{id}/review/force` has no body and accepts only held waiting
orders, without a pre-trade run. It returns an `accept` decision and the order:
`committed` in hold mode (with `venueSend` for a trading order), `filled` in
immediate mode. A review without hold or an account blocked by its own flag or
group returns 409 `conflict`. A blocked order keeps waiting with its hold;
lift the block before forcing it. A trading force has the same binding and venue
pre-check refusals as confirm (403, 404, 409, leaving the order waiting) and the
same 500 rule: check `GET /orders/{id}` before retrying.

Submit, send-paper, send-live, review confirm, force and review cancel responses
may include `alertFailure` with `step` (`publish` or `close`) and `message`, only
when the order decision committed but its alert step failed. The status code is
unchanged. This member is absent from the ordinary `/confirm` and `/cancel`
shortcuts and from event reproduction. See [Actionable alerts](alerts.md) for
the review alert and its lifecycle.

## Backups

Restoring an archive preserves the installation's active signing key and its
private material. Imported keys are inactive public identities. All existing
signing identities are retained, including retired keys omitted from the archive.
A failed restore can leave its imported public identities behind.

A release build copies the database before a migration. `GET
/database/pre-migration-backups` lists these raw SQLite copies; `POST
/database/pre-migration-backups/{id}/download` downloads one and `DELETE
/database/pre-migration-backups/{id}` deletes it. Both download and delete
are audited. Officer never deletes a copy itself. See
[Migrations and upgrades](configuration.md#migrations-and-upgrades).

An archive exported by a non-release build has
`nonRelease: true` in its manifest. A release build refuses it with `422`
`non_release_archive` before decoding its data, so an `edge` backup restores
only into a non-release build.

Before it commits, a restore seeds balances into an isolated engine: those it
wrote, the stored balances of every account it reactivated and, for an online
restore that rebuilds the engine because of its balances, every active balance
of the resulting state. It does so when the restore changes the short-sale
proceeds of any active balance, also by only deleting balances, or clears the
average entry price or P&L halt of an open position and leaves neither. With none
to seed no engine is started. A balance the engine refuses to seed, for example
its short-sale proceeds, fails the whole restore with `422` `validation`, and
nothing is stored. The answer names the account and asset, the proceeds
currency when the engine refused proceeds, and the engine's code, reason and
details; after such a change that can be a balance the archive did not touch.

Officer installs this check itself; a custom host must
[install it](development.md). Without it a restore is refused when it writes
balances or changes an account status, and an online restore also when it
rebuilds the engine because of its balances, even by only deleting them, while
any active balance remains.

The rebuild has the costs listed in [Account status](#account-status). A
tighten-only restore is refused with `loosening_refused` when it needs one for
its balances while any rate limit was stored before it, because the rebuild
resets every rate-limit window, and when it raises or removes a stored
`maxPosition` or adds, raises or removes a `maxShort`.

A row restored from an archive written before short-sale proceeds were recorded
has none, as does a short opened by such a version. Officer does not
reconstruct them and changes no balance for it: the sale's money stays in the
free balance. Reconcile such a short with adjustments: set its `shortProceeds`
and lower the currency's free balance by the same amount.

A restore in a non-release build disables enabled trading connections it
restores. Its summary names those disabled for this reason in
`tradingDisabledNonRelease`; a connection disabled because its credentials
could not be opened is named in `tradingCredentialsUnavailable` instead. The
OpenAPI document describes the restore request and summary.

## Trading

Trading credentials are JSON objects accepted on write; no trading route or
MCP tool returns them. A backup export carries the stored credentials according
to its `credentialForm`: sealed under a master key, plaintext without one, as with
market-data credentials. Modes are `paper` and `live`, and both are created,
enabled and restored alike, with or without a master key. `GET /credential-storage` and
the MCP tool `get_credential_storage` report whether stored credentials are
sealed under the master key and, when they are not, whether trading connections
or market-data sources hold keys in plain text. `GET /credential-storage` also
reports `sealedAt`, when the database was sealed, and `resealedSecrets`, how
many stored secret values that sealing re-sealed - `null` and `0` for a
database never sealed; the MCP tool reports neither.

Trading and market-data setting updates match stored names without case.
A blank string keeps the stored value. A request containing two names that
differ only by case is refused with `validation`.

Officer refuses to move a symbol mapping to another asset pair or remove it
while an active order on that connection and asset pair awaits acknowledgement.
The original symbol is needed for reconciliation. The response is HTTP 409 with
`trading_mapping_pending`. Enabling or disabling the same pair is allowed.

Trading and market-data instrument writes require `missingAsset` for the
base and quote together. Both codes are checked before either is registered.
With `reject`, an unknown code returns `asset_missing`. With `create`, each
new asset is audited as `create_asset` with detail `create_asset_on_request`.
An invalid code returns `validation` and an unknown connection or source
returns `not_found`. Neither registers an asset.

In a non-release build, creating a trading connection enabled or enabling an
existing one requires `nonReleaseConfirmed: true`, accepted only on the panel
mirror `/app/api/v1`. Without panel confirmation the server answers `403`
`non_release_confirmation_required`. `/api/v1` and MCP cannot enable trading;
disabling needs no confirmation. A release build ignores the member. In the
panel, enabling opens a warning dialog; only **Enable trading** in that dialog
sends the confirmation.

A venue-linked order is managed by its venue connection. Manual execution
reports, confirm and cancel refuse it with `venue_order_managed`. Trading MCP
tools follow the catalog rule above: `send_paper_order` ships enabled and
every other mutating trading tool ships disabled.

Access to a connection is granted to an Officer account or an account group:
`PUT` and `DELETE /trading/connections/{id}/access` take `account` or
`accountGroup`, as do the MCP tools `grant_trading_access` and
`revoke_trading_access`, though a grant through MCP is refused with
`loosening_refused` (see MCP tools). A member account sends through its
group's grant; the account's own grant on the same connection wins. On
providers with unlinked fees a connection without a fee account books them to
the one account that can send through it; when none or several can, each fee
is skipped with a `venue_fee_skipped` audit. A group grant, or a grant to a
second account, needs the fee account there and is refused with
`fee_account_required` without one.

Paper and live sends require `destination.route`, a JSON object. The built-in
Alpaca, Binance, Bybit, Coinbase, IB, eToro, OKX, Kraken, Bitget and OpenAlgo
providers require `amountKind: "quantity"`. All except OpenAlgo support only the `timeInForce` route
field. OpenAlgo requires `product`. Values are case-sensitive and are never
normalized:

- Alpaca requires `day`, `gtc`, `opg`, `cls`, `ioc` or `fok`. Good till cancelled
  is `{"timeInForce":"gtc"}`; uppercase `GTC` is refused locally with the
  allowed spellings, before an order or reservation is created or an order is
  sent to the venue. Crypto allows only `gtc` or `ioc`; a fractional equity
  quantity requires a fractionable asset and `day`.
- Binance requires `{"timeInForce":"GTC"}`, `{"timeInForce":"IOC"}` or
  `{"timeInForce":"FOK"}` for a limit order and `{}` for a market order.
- Bybit, Coinbase and OKX require `{"timeInForce":"GTC"}`, `{"timeInForce":"IOC"}`
  or `{"timeInForce":"FOK"}` for a limit order and `{}` for a market order.
- Kraken requires `{"timeInForce":"GTC"}` or `{"timeInForce":"IOC"}` for
  a limit order and `{}` for a market order.
- Bitget requires `{"timeInForce":"GTC"}`, `{"timeInForce":"IOC"}` or
  `{"timeInForce":"FOK"}` for a limit order and `{}` for a market sell.
  A Bitget buy requires a limit price. The venue sizes market buys in quote
  currency, so a quantity cannot be forwarded as a market buy.
- IB requires `{"timeInForce":"day"}`, `{"timeInForce":"gtc"}` or
  `{"timeInForce":"ioc"}`. Crypto buys require a limit price; crypto market
  buys are unsupported.
- eToro uses `{}` for market orders or `{"timeInForce":"ioc"}` for an IOC
  limit buy. Limit sells are unsupported.
- OpenAlgo requires `{"product":"CNC"}` or `{"product":"MIS"}`, with no default
  and no time-in-force field.

The `ib` provider trades through a running TWS or IB Gateway session over the
TWS API. Its credentials are `{host, port, clientId?}`: host and port are
required, and Officer derives a client ID from the connection when none is
given. These values are not secret; the connection status returns them under
`settings`, and the panel prefills its settings dialog from them. The route is
`{"timeInForce": "day" | "gtc" | "ioc"}`. An IB order goes out only through a
grant bound to a venue account, the IB account ID; a grant without one cannot
carry an order. Commissions arrive with their fills. IB returns executions only
since local midnight: when reconciliation needs older executions, the order
stays pending and the connection shows a diagnostic. It
never treats the order as missing and never infers a fill.

The `kraken` provider uses spot live keys only. Supply `{apiKey, apiSecret}`
with the base64 secret as issued by Kraken. Enable account and order queries,
trade history, Query ledger entries, order creation and WebSocket access.
Use one API key per sender so its nonce advances in order.
Trade IDs identify booked fills even when equal-time executions arrive out of
order. A history missing a booked trade or changing its quantity or price is
refused. Ledger fees are fetched across all order trades in
[batches of 20 IDs](https://docs.kraken.com/api-reference/account-data/query-ledgers).

The `bitget` provider uses Classic spot `{apiKey, apiSecret, passphrase}`.
Use a demo key in paper mode and a live key in live mode. Grant read and trade
access. Disable BGB fee deduction in the account settings; connections with it
enabled and fills reporting a deduction are refused. Both providers use private order notifications and reconcile fills
and fees with the venue's trade history after a disconnect. Neither needs
withdrawal access. Bitget market sells send `force: "gtc"`, which the
[venue requires but ignores for market orders](https://www.bitget.com/legacy-docs/classic/spot/trade/Place-Order).

Kraken execution notifications may omit the client order ID, cumulative quantity
or order status. IDs anywhere in a frame correlate all its rows; all evidence is
recorded before delivery. Unmatched rows retain progress and request lookup only
while tracked orders await an ID. That evidence is pruned when none does.
Bitget notifications require `accBaseVolume`. Supplied fields must be valid.
Each connection tracks at most 4096 orders and 4096 progress records; exhaustion
is an error. Evidence survives reconnects until history catches up or Officer
releases the order. Unknown client IDs are released.

Lookup uses a remembered venue ID when the stored ID is missing. Without one,
Kraken reports absence only for present, empty open and closed query objects
without a positive closed `count`. A matching client ID wins regardless of other
rows or `count`; unrelated rows alone are an error. Bitget reports absence for
an empty list or error `43001` only with a stored creation time whose age is
nonnegative and below 1h55m. The
[venue limits client ID queries to two hours](https://www.bitget.com/docs/classic/changelog/2025-03).
Officer waits two minutes before cancelling an absent placement. Stream evidence
blocks absence; lookup errors retain the hold. A known venue ID is never absent.
An order cancelled as absent can still reach the venue. When a notification
or a lookup after a reconnect shows it, Officer reads its state at the venue
and, unless it ended there with no further fill, blocks the account: Officer
holds neither the order's reservation nor its fills. The reason names the order,
the connection, the venue order ID and its state there; correct the balances
before unblocking. After a restart only a notification reveals such an order.

The `okx` provider requires `{apiKey, apiSecret, passphrase, site}` credentials.
All four fields are required. `site` is the OKX site the account is registered
on: `www.okx.com` for global accounts, `my.okx.com` for EEA accounts or
`app.okx.com` for US and Australian accounts. The connection status returns
`site` under `settings`, never API key, API secret or passphrase values. Paper
mode uses OKX demo trading with demo API keys; live mode uses live trading. Only
spot cash trading is supported, with no venue account binding.

The `coinbase` provider trades spot through Coinbase Advanced Trade in live
mode only. Creating a paper connection is refused with `422` at `/mode`.
Its credentials are `{apiKeyId, apiKeySecret}`: the CDP API key ID
`organizations/{org}/apiKeys/{id}` and its Secret, an EC P-256 private key as an
unencrypted SEC1 PEM (`-----BEGIN EC PRIVATE KEY-----`), with line breaks or
with the `\n` escapes the Coinbase key dialog shows.
Both are secret; the connection status returns only whether
each is present. Requests use ES256 JWT authentication, the only key type
Advanced Trade accepts, so Ed25519 keys are refused. One CDP key trades one
portfolio; there is no venue account. The route is
`{"timeInForce":"GTC"|"IOC"|"FOK"}` for a limit order and `{}` for a market
order. Symbol verification reads `GET /api/v3/brokerage/products/{symbol}`;
search reads the SPOT catalogue from `GET /api/v3/brokerage/products`.
Commissions arrive with fills, in the product's quote currency. When
reconciliation needs history that Coinbase gates behind an SCA proof token,
the order stays pending and the connection shows a diagnostic. It never
treats the order as missing and never infers a fill.

The `openalgo` provider uses `{url, wsUrl, apiKey}`. The addresses are non-secret
settings returned under `settings`; the API key is write-only. Paper requires
OpenAlgo's analyzer mode and live requires live mode, checked at account check
and pre-check. OpenAlgo has no account ID: identity is
`<broker> <analyze|live> <url>`, so changing an existing connection's REST url is
refused; a wsUrl change must carry apiKey, because Officer does not send a
stored key to a new address. Quantity orders use whole numbers in multiples of
the lot size, limit prices are multiples of the tick size, and currency is INR.
NSE and BSE symbols use the form `NSE:SYMBOL`. Semi-auto mode queues orders in
OpenAlgo's Action Center; their outcome stays unknown with a diagnostic.
Reconciliation reads `orderstatus` and `tradebook` per order, covering the
current trading day. Placement and order status requests send the same
`"Pit Officer"` strategy, as required by the
[order status contract](https://docs.openalgo.in/api-documentation/v1/orders-api/orderstatus).
Fills are booked only at a final status; a closed order's
fills require the order
stream's filled quantity to match the trade book. No commission is reported.

Execution (provider `execution`) takes credentials `{}` and fills orders inside
Officer, in paper or live mode; it sends no requests to external venues. The
send operation must match the connection mode, and a live connection asks for
the same confirmations and permissions as any other live one. It accepts
quantity and quote-volume orders with `destination.route: {}`.
The provider and destination advertise this capability as `volumeOrders`.
See [price and amount rules](test_trading.md#prices-and-the-send-path)
for the quantity a quote volume fills. It uses Officer asset codes directly,
without an external symbol mapping. Its saved execution rules
are checked from top to bottom; the first matching mask wins. An unknown symbol
is refused with `execution_policy_no_match`. Only orders sent to this connection
are processed; a normal `hold` submission stays open. `GET` and
`PUT /trading/connections/{id}/test-policy` read and replace that policy through
REST; `get_test_execution_policy` and `set_test_execution_policy` do the same
through MCP. The policy write alone permits an agent to replace execution rules;
other trading setup remains subject to the restrictions above. An account may
access any combination of provider kinds and paper/live modes. Effective access
includes own and group grants, including disabled connections. A successful
change that first creates mixed paper/live access publishes an account-named
warning alert. Repeated writes while already mixed do not repeat it; removing
the mixed access and later restoring it publishes another alert. The panel
shows a current warning beside its effective venue count and in its access dialog.
A change that takes an account from fewer than two to at least two distinct
live connections of any provider publishes one `multiple_live_connections`
alert. While the account has at least two, the panel notes that they share its
balance and limits in Officer.

Account `venueAccess` sorting orders by the effective number of distinct
connections, combining direct and inherited grants, including disabled
connections and deduplicating overlap. The row's `venueAccess` flag and the
`any`/`none` filters retain their boolean meaning. Reads and acknowledgement for
both trading-access alert types use the installed account scope. Hidden events
contribute no unread or total count. Delivery completes synchronously after
administrative locks and restore runtime completion. Warning-only failures use
`trading_access_notification_failed`; joined operational completion failures use
`trading_access_completion_failed` and require service reconciliation as well.
Acknowledging the alert records awareness and changes no access or orders.
If notification fails after persistence, `409`
`trading_access_notification_failed` explicitly reports that access was saved;
review current access and alerts before retrying the mutation.
See the [Execution guide](test_trading.md) for setup and examples.

Paper sends use `POST /orders/send-paper` or `send_paper_order`; live sends use
`POST /orders/send-live` or `send_live_order`, with the same checks and outcomes.
`acknowledged` means the venue accepted. `refused` means a definitive refusal by
the venue or Officer provably did not hand it the order, recorded cancelled with
leaves 0 and reservation released; `error` says why.
`unknown` means the call could not establish the outcome or read the stored link,
or the venue refused but cancellation is not recorded yet or could not be
confirmed; `error` says why. `GET /orders/{id}` is authoritative, and the runtime
reconciles orders that reached the send step, retrying cancellation after a
refusal.
MCP results for `submit_order`, `send_paper_order` and `send_live_order` also
include the optional `alertFailure` member when the committed order's alert step
fails.

## Registering a missing asset

Supply `missingAsset=reject|create` on adjustments, manual realized P&L
corrections, instrument mappings and position limits. It is also required
for a nonempty currency on account or group creation or currency changes
(including the default group), and for rate or order-size limits naming
an asset. Known codes require the same choice. Omitting it returns 422.
The corresponding MCP tools take `missingAsset` as a separate argument.

On `POST /accounts/{code}/adjustments`, `missingAsset` covers only the adjusted
asset. An operator can include
`"shortProceeds":{"currency":"USD","amount":{"mode":"delta","value":"-100.00"}}`
alongside other fields. Using the adjusted asset as the currency returns 422
`validation` at `/shortProceeds/currency`. An unregistered currency returns
404 `asset_missing` for that code, even with `create`.
Use `absolute` to replace an amount, including zero to clear it, or `delta`
to change it. Omission or null leaves proceeds unchanged. Repeated keys
at any level, including case variants, are refused. Each currency requires
a separate, independently committed request. Clear other currencies before
closing a short. The engine checks the combined operation and can reject it
with a recorded reason and details. POST and both history lists echo the
request and return `outcome.accepted.shortProceeds` as an array of
`{currency, delta, result, costBasis}` with exact decimal strings. The named
currency is required in every accepted result, including a zero delta.
`costBasis` is empty when unknown or no proceeds remain. Without a proceeds
request the array is empty.

Optional `shortProceeds.costBasis` states the signed cost of the whole resulting
amount in account currency. An omitted or empty cost preserves the engine's cost
per unit; when the currency had no proceeds, that cost is unknown. The engine
ignores a stated cost for proceeds in account currency. A cost with an absolute
zero (`0`, `0.00`, `-0`) is refused with 422 `validation` at
`/shortProceeds/costBasis`, as is a malformed cost. To set only the cost, send
`amount` in delta mode with value `"0"`. To recover a cost-basis halt, state the
cost of any remaining proceeds and the average entry price if unknown, then
restate halted position realized P&L, then reset account P&L only if its own P&L
is halted. Unblock the account last if the stop blocked it. Cost alone does not
resume a halted calculation.

Start with `reject`. An unknown code returns 404 `asset_missing` with the
asset code. Check it before retrying with `create`. Creation on request
is audited as `create_asset` with detail `create_asset_on_request`.
An agent cannot register an adjustment asset or write instrument mappings.
Clearing a currency needs no asset choice. P&L bounds require an existing
currency and ignore this choice.

Order intake and execution-report recording (including commission currency)
register unfamiliar assets without this argument. The trading runtime
explicitly selects `create` when recording venue fees. Backup restore and
startup hydration do not ask for registration consent.

## Adding and editing keyed limits

Send `POST` to add a barrier at a new key or `PUT` to create or replace the
barrier at that key. Both methods accept the same request body and query
parameters. Use `missingAccount` for a named account and `missingAsset` for
an asset on rate, order-size and position limits on these paths:

- `/limits/rate`
- `/limits/order-size`
- `/limits/position`
- `/limits/spot-funds-pnl-bounds`
- `/limits/spot-funds-unrealized-pnl-bounds`
- `/limits/spot-funds-total-pnl-bounds`

Both return the stored barrier, with `201 Created` for POST and `200 OK` for PUT.
A POST to an existing key returns `409` with code `limit_exists` and leaves the
barrier intact. Use PUT to edit the barrier. POST and PUT both return
`409` with code `conflict` for an archived account, including all three
Spot Funds P&L bounds.

Every body above accepts `mode` with one of the values `reject`,
`review_without_hold` or `review_with_hold`. An absent or empty mode means
`reject`. An unknown mode returns `422` with code `validation` at `/mode`.
The mode is part of the key, so a reject and a review barrier can share a
target. Changing a barrier's mode requires deleting it and adding a barrier
with the new mode.

An SDK validation refusal during runtime configuration returns `422` with code
`validation` and the SDK's message. An SDK refusal while registering a built-in
policy during a first-barrier engine build returns `500`.

`DELETE /limits` accepts `mode` for each of these policies. An absent or empty
mode addresses the reject barrier. An unknown mode returns `422 validation`.

`GET /limits` accepts a non-empty `mode` filter with a specific policy
(`rate`, `order_size`, `position`, or one of the three P&L-bound policies).
An absent or empty mode leaves the list unfiltered by mode. `total` counts the
filtered barriers before paging. A non-empty mode with an unsupported policy
or an unknown mode is refused with `422 validation`. Every barrier row carries
its rule `mode`. Only `spot_funds_limit_mode` carries `mode: null`, with its
fund-control setting under `values.spotFundsLimitMode.mode`.

## Spot Funds P&L bounds

For scope `account`, a realized, unrealized or total P&L bound must use the
account's effective currency, resolved from the account, its group, then the
default group. This includes the currency of the account a
`missingAccount=create` request would create, which inherits the default
group's currency. If no currency resolves, the bound is refused. REST returns
`409` with code `pnl_bound_currency_mismatch`. MCP `add_limit` and
`update_limit` return the same code and message. The rule does not apply to
`account_group` or `global` scope. With `missingAccount=reject`, REST and
`add_limit` return `account_missing` for an unknown account (HTTP `404`
in REST). Barriers already stored are not re-checked.

An unrealized or total P&L bound needs a price for every asset the account
holds: an order of an account that holds an asset without a price is rejected
and blocks the account, as the realized bound does when it cannot calculate the
P&L.

## Position limit

The SDK's SpotFunds policy enforces the non-negative ceilings of each
(account, asset) pair; Officer stores exact decimal strings and computes no
position or decision. A barrier carries `maxPosition`, `maxShort` or both.
A buy adds the order to the owned position
(`available + held`) plus open positive `incoming`. A sell subtracts the order
from the owned position less open positive `held`. `maxPosition` bounds the
absolute position on both sides: a buy projected above it or a sell projected
below minus it exceeds it. `maxShort` bounds sells only: a sell projected below
minus it exceeds it. A projection equal to a ceiling does not exceed that
ceiling. Within one rule mode the smaller of the two bounds a sale below zero,
and the modes act independently.
An exceeded ceiling refuses the order in `reject` mode and requests review in
either review mode, so a zero `maxShort` refuses every sale below zero in
`reject` and sends it to review in a review mode.
The reject is policy `SpotFundsPolicy`, scope `order`, code
`position_limit_exceeded`, reason "position limit exceeded", with details
`asset {asset}, side long|short, projected worst-case position {projected}, limit {limit}`;
the account is not blocked.

One `maxShort` on the account and asset, whatever its mode, lifts only the
availability check of the sold asset. The settlement side of the sale still
follows the funds mode, as a negative price needs money. Removing the last
`maxShort` restores `insufficient_funds` in `enforce`. A buy within the part of
the open short that the asset's positive `incoming`, usually from open buys,
does not cover yet is not refused for funds in any mode; only the rest needs
money, checked per the global funds mode. A working buy-back holds its whole
cost without that check, and releases no short-sale proceeds until its
fill, so free money can go negative while it works, even when it is profitable,
and after a losing one. While free money in a currency is negative, a sale that
opens or extends a short settled in that currency triggers
`short_sale_restriction` per the global funds mode.

A payment received in the shorted asset for another trade covers the short
like a purchase and releases the matching share of proceeds; fee rebates and
released proceeds received in that asset, and trades of instruments settled in
their own asset, release proceeds only when they close the short completely.

`POST /limits/position` and `PUT /limits/position` take
`{scope, account, asset, maxPosition, maxShort, mode}` with scope
`account_asset`, a required asset, an optional rule mode and at least one
ceiling. Each ceiling is a non-negative exact decimal in plain notation; zero is
valid, and an absent or empty one is unset. PUT replaces the whole barrier: a
body with only `maxPosition` removes a stored `maxShort`. A negative or
non-decimal ceiling answers `422` `validation` at its field, and a body with
neither ceiling answers `422` `validation`. `missingAsset=create|reject` is always
required. `missingAccount=create|reject` is
required when an account is named, choosing whether to register a missing
account or refuse with `404`. In single-account mode an omitted or empty
account stands for that account. The answer is
`{"positionLimit": {scope, account, asset, maxPosition, maxShort, mode}}`, read
back as stored; both ceilings are always present, an unset one as `""`.

`GET /limits` lists the barrier as kind `position_limit`, scope `account_asset`,
with `values.position.maxPosition` and `values.position.maxShort`, an unset one
as `""`; `policy=position` selects it alone and `policy=all` includes it.
`maxShort` is not a sort key. The account answer includes `limits.positionLimits`,
always an array, and account-scoped callers see only their visible accounts'
pairs. `DELETE /limits?policy=position_limit&scope=account_asset&account=acc-1&asset=BTC`
clears the reject barrier for that pair and answers `204`, or `404` when no
reject barrier is stored. Pass `mode` to clear a review barrier.

Every change applies from the next order without a restart. The stored set is
what every engine build takes, a restart and a backup restore included.
Position barriers apply in all four Spot Funds fund-control modes.

## Spot Funds limit mode

The Officer-level policy `spot_funds_limit_mode` decides whether the Spot Funds
policy refuses an order for lack of funds or holdings. It is not an engine
policy: Officer stores it and applies it to the running engine. It takes the
`global` scope only and covers every account; there is no per-account or
per-group mode. With no row stored the effective mode is `enforce`, the
documented default. First-run setup completes only once the row is stored; a
database set up before that requirement may have none.

- `enforce` refuses an order that lacks funds or holdings.
- `review_with_hold` requests review on a funds shortfall and holds the full
  amount, which can take available funds negative. A confirmed order retains
  the hold.
- `review_without_hold` requests review on a funds shortfall without holding
  funds while review is pending. Confirmed and drop-copy orders use
  `track_only` without a review mark. Overflow still rejects.
- `track_only` does not refuse on funds but records every hold, so balances and
  positions may go negative: an account trades from zero without prepared
  balances.

In every mode a sale of an asset under a position barrier's `maxShort` is
bounded by it, not by holdings, and a buy within the part of the open short
that the asset's positive `incoming`, usually from open buys, does not cover
yet is not refused for funds; only the rest needs money, checked per the mode
in force.

P&L-bound, rate, order-size and position barriers apply in all four modes
according to their own rule modes.

`GET /limits/spot-funds-limit-mode` answers
`{mode, stored, accountsWithoutCurrency}`. `stored` is whether the row is
stored; with none, `mode` is `enforce`. `accountsWithoutCurrency` is always an
array: the codes of visible accounts
without an effective currency to which a Spot Funds P&L bound applies. Their
P&L halts, so the bound blocks them. The panel shows them as a warning while the
mode is `track_only`.

`PUT /limits/spot-funds-limit-mode` takes `{scope, mode}` with scope `global`,
applies it live without a restart or an engine rebuild, and answers
`{"spotFundsLimitMode": {scope, mode}}` read back as stored, without the
no-currency list. A body naming an account, account group or asset is refused
with 422. Switching back to `enforce` resets no balance; orders that need funds
against a negative balance are refused again.

`GET /limits` always lists one row of kind `spot_funds_limit_mode` on
the `global` scope, with `values.spotFundsLimitMode.mode`. When no setting is
stored, the row shows the effective default `enforce`;
`policy=spot_funds_limit_mode` selects it alone.
`DELETE /limits?policy=spot_funds_limit_mode&scope=global` is refused with 422:
the policy is permanent. Change its mode through `PUT` instead.

For tighten-only writes, the core ranks `enforce` above both equally ranked
review modes, and both review modes above `track_only`. A switch to a lower
rank is refused with `loosening_refused`. The MCP tool `get_spot_funds_limit_mode`
can return any of the four values.

The stored mode is what every later engine build takes, a restart and a backup
restore included: the mode travels with the backup's general settings, and a
restore applies it to the running engine.

The panel lists it on the Policies page as one permanent global policy row.
Edit that row to change the setting. Other policies are selected through the
Orders, P&L, and Confirmation and review groups. Each policy links to its wiki
section.

## Single-account mode

In single-account mode every client request acts on one default account. The
mode is stored and read once, when the process starts. `GET /account-mode`
answers the stored `mode` (`single`, `multi`, or `null` until chosen, which
behaves as `multi`) and `account`, the `features` the running process enforces,
`restartRequired`, and `live`. `PUT /account-mode` stores the next mode. Before
the first-run setup is complete, while `live` is `true`, the running process
takes it at once and the answer carries `live: true`; otherwise it leaves the
running process unchanged, and the change takes effect after
`POST /service/restart`. A host that runs an account scope of its own always
answers `live: false`. `single` takes the named account, which must exist; with
none named, the one existing account, or a new account `default` when there is
none. Several accounts without one named are refused with 422 with constraint
`required` at pointer `/account`, and a running single-account mode accepts
only its own account (409 `accounts_not_managed`: put `multi` into effect
first). An archived account, named or selected automatically, is refused
with 409 `conflict`. If a restore removed the running default, selecting it
again cancels a pending switch. Officer recreates it at startup.
A database reset or a backup restore that changes the stored choice is
reported by `restartRequired` too.

While the mode runs:

- An `account` omitted from a request body, a query parameter or an MCP input
  means the default account. A route that carries the account in its path, such
  as `GET /accounts/{code}` or `POST /accounts/{code}/adjustments`, still takes
  it there: the client sends the code `features.account` reports.
- With the account omitted, `missingAccount` is not needed: an omitted policy is
  `reject`, as the default account always exists, except for a drop-copy, which
  can never refuse a missing account and always uses `create`, in either mode.
  With the account named, in the path or as `account`, the default account
  included, `missingAccount` is required as in multi-account mode (422 with
  constraint `required` at pointer `/missingAccount`).
  Paper submission (`POST /orders/send-paper`, `send_paper_order`) is an
  exception: it does not use `missingAccount` and never creates an account;
  the account must already exist.
- Another account is refused with 422 with constraint `single_account_mode` at
  pointer `/account`, any account group with 422 with constraint
  `single_account_mode` at pointer `/accountGroup`, and an order of another
  account is not found. The `account` query parameter of the balance, adjustment,
  trade and audit lists and of `GET /limits` is a text filter, not an account
  input: it narrows the rows the mode shows, so another account's code answers
  200 with no rows. The `account` match of the MCP `list_trades` tool is also a
  text filter and returns no rows for another account's code.
- Creating or deleting an account, `PUT /accounts/{code}` even on the default
  account, setting an account's group, any group change, and the default-group
  currency are refused with 409 `accounts_not_managed`. The default account's
  currency, notes and block state change as usual.
- Lists and counts show the default account's rows and rows of no account;
  groups, trading grants and fee accounts of other accounts are hidden. Venue
  executions and fees still post to the account they belong to.
- Creating a trading connection, and enabling one, grants the default account
  access to it when the account has none, its own or its group's; the system
  writes the grant and the audit records it as such. A refused grant is the
  error of that create or enable, whose own change is already stored and
  started. The `ib` provider is the exception: its grant names the IB account
  ID orders go through, which the client chooses among the accounts the
  gateway manages, so the client writes that grant with
  `PUT /trading/connections/{id}/access`.

The mode narrows what clients see, not what they may do: backup export, backup
restore and `POST /database/reset` act on every account, and any client can
switch the mode.

MCP tool input schemas follow the mode in effect when the session opens. In
single-account mode `account` and `missingAccount` are optional and
`accountGroup` is not a property. An HTTP session opened before the mode in
effect changed - a database reset returns Officer to the first-run setup, which
takes a mode at once - ends: its next request answers 404, and the client opens
a new session.

## Audit source

Every control-plane action is recorded with the surface it arrived on. The
source is derived from the mount point that served the request, never from a
client-supplied header or body: `/api/v1` stamps the API source and
`/app/api/v1` the panel source, so a client selects the recorded source by
selecting the path.
