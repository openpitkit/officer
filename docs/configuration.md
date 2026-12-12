# Configuration reference

Pit Officer is configured through environment variables and command-line flags.
Precedence is flags, then the environment, then the built-in defaults - except
for the runtime library path, whose flag must match the environment (see
below). An empty
environment value is treated as unset for `PIT_OFFICER_HTTP_ADDR`,
`PIT_OFFICER_SQLITE_PATH`, `OPENPIT_RUNTIME_LIBRARY_PATH`, and
`PIT_OFFICER_ALLOWED_HOSTS`, so it does not shadow the default; for the two
master-key variables an empty value is configured but invalid, not absent.

To install and start Officer from the published Docker image, see the
[quickstart](quickstart.md).

The run mode is not configured here - it comes from the subcommand.

| Environment variable | Flag | Default | Applies to |
| --- | --- | --- | --- |
| `PIT_OFFICER_HTTP_ADDR` | `-http-addr` | `127.0.0.1:0` | `serve`; also read by `healthcheck` as the fallback address when no runtime-state file is found |
| `PIT_OFFICER_ALLOWED_HOSTS` | - | _(empty)_ | `serve`; `dashboard` and `healthcheck` also refuse to start on an invalid value |
| `PIT_OFFICER_SQLITE_PATH` | `-sqlite-path` | `pit-officer.db` | `serve`, `dashboard`, `healthcheck`; a non-release build derives its own database file from it; it alone determines the runtime-state directory |
| `OPENPIT_RUNTIME_LIBRARY_PATH` | `-runtime-library-path` | _(empty)_ | `serve` |
| `PIT_OFFICER_OPEN_BROWSER` | `-open-browser` | `true` | `serve` |
| `PIT_OFFICER_MASTER_KEY` | - | _(empty)_ | `serve` |
| `PIT_OFFICER_MASTER_KEY_FILE` | `-master-key-file` | _(empty)_ | `serve` |
| `PIT_OFFICER_INIT_CONFIG` | `-init <path>` | _(empty)_ | `serve`; requires unfinished setup |

## Unattended first run

To create a local configuration without the setup wizard, run from the checkout:

```sh
./pit-officer serve -init examples/setup/simple.json
```

The supplied JSON chooses one default account, `enforce` funds checks, disabled
encryption and signing, and `open` access without a password. Supplying the
configuration confirms those choices; there is no separate acknowledgment field.
`accountMode` also accepts `multi`. `fundsLimitMode` accepts `enforce`,
`review_with_hold`, `review_without_hold`, and `track_only`.
`encryption` accepts `enabled` when a master key is supplied separately; disabled
encryption refuses a configured key. Every field is required; unknown fields,
invalid values and extra JSON values fail startup before database creation.
This format supports open access and disabled signing.

The file is decoded and validated while loading CLI configuration. `-init`
requires a non-empty path; malformed JSON fails before the database is opened.
If setup has already completed, initialization fails explicitly and keeps the
database. Start without `-init` to reuse it, or use a `run-serve-reset*` recipe
to move it aside and initialize afresh. An unfinished setup, including after a
database reset, can be completed with `-init`. Ordinary restarts use no init
configuration; a service-requested restart removes the one-time init inputs.
In a non-release build,
the option creates a fresh build-specific database without the data-choice
screen; it never copies the release database. Without the option, first run
keeps its interactive behavior.

## Subcommands

`pit-officer` carries four:

- `serve` - the always-on service: dashboard, REST API, and MCP over streamable
  HTTP. It binds `127.0.0.1:0` - loopback, OS-assigned free port.
- `dashboard` - print a running instance's URLs and open it in the browser; it
  reads the address `serve` published next to the database, so both need the
  same database path.
- `healthcheck` - probe a running instance's `/healthz` and exit non-zero if it
  is not 200. The container image runs it as its Docker `HEALTHCHECK`.
- `mcp` - list the MCP tools over stdio, for catalogues that start a server to
  read its tools. It runs none of them: agents connect to `/mcp` on a running
  `serve`. It takes no arguments and reads no configuration.

## Authorization

The panel's [actionable alerts](alerts.md) keep read state for the trusted
operator principal across sessions. Alert business types and additional delivery
channels are programmatic registrations, with no extra environment switches.

Pit Officer has three access states. The state is kept in the database, not
in the environment: a new database starts in `setup`, and so does the one
`POST /database/reset` recreates. First-run setup completes in the panel with
`POST /app/api/v1/setup/complete`, choosing `open` or `token`. The operator can
then switch between those modes with `PUT /app/api/v1/access/mode`, with no
restart; only a database reset returns to `setup`. A backup carries no access
state, so a restore keeps the state, the password, the tokens, and the sessions.

- **`setup`** - `/api/v1`, including the route manifest, and `/mcp` answer
  `503` `setup_required`. The panel's API on `/app/api/v1` admits only routes
  marked `duringSetup`, without credentials; the rest answer the same error.
- **`open`** - no surface asks for credentials: Officer authorizes every
  request that passes the browser checks below.
- **`token`** - each HTTP surface admits only its own credential: the REST API
  on `/api/v1` the API token, `pit_api_...`; MCP over HTTP on `/mcp` the agent
  token, `pit_officer_mcp_...`; the panel's API on `/app/api/v1` a session that
  signing in with the panel password (`POST /app/api/v1/session`) opens. An
  agent token issued by 0.1 or 0.2 starts with `pit_mcp_` and stays valid,
  with no change to the agent's configuration, until it is regenerated. A
  token is sent as `Authorization: Bearer <token>`. The other surface's token
  is refused with `403` `wrong_token`, a missing or unknown credential with
  `401` `unauthorized`.

In `setup`, `/healthz`, `/docs` and its files, `/api/openapi.yaml`, and the
panel's static files answer. `GET /app/api/v1/session`, the four setup routes,
and the panel mirror's routes marked `duringSetup` answer; public sign-in and
recovery routes refuse with `503` `setup_required`.

Completing setup in `token` or switching to it sets the panel password,
issues both tokens and requires a [valid new password](api.md#panel-access).
`GET /app/api/v1/access/tokens/{kind}` answers a token and
`POST /app/api/v1/access/tokens/{kind}/regenerate` reissues it; a reissued token
replaces the old one at once. Switching to `open` deletes the password, both
tokens, and every session. The bodies of these routes are in
[Panel access](api.md#panel-access) in the API notes.

In `token` mode the server refuses a protected `/app/api/v1` request without a
live panel session with `401` `unauthorized`. The public session and recovery
routes need no session.

A forgotten panel password is reset with a one-time recovery code:
`POST /app/api/v1/session/recovery` asks for one, and
`POST /app/api/v1/session/recovery/reset` sets a new password with it. Officer
prints the code to its standard error - under Docker the container log
(`docker logs pit-officer` for the container the [quickstart](quickstart.md)
starts), otherwise the terminal running `pit-officer serve`:

```text
Pit Officer panel recovery code: XXXX-XXXX-XXXX (single use, valid 15 minutes)
```

The code is written there and nowhere else: neither the service log the panel
shows, nor the audit record, nor any response carries it. It is valid for 15
minutes and one use; five wrong attempts, a password change, or a restart void
it. While a code is valid, a new request issues no other, and a new code is
issued at most once a minute. A reset with the code ends every session and
leaves both tokens as they are.

In every state each HTTP request first passes three checks, made before
credentials are read and before the request reaches a handler:

- the `Host` header must name an allowed host (see below), or the request is
  refused with `403` `host_not_allowed`;
- a request other than `GET`, `HEAD`, or `OPTIONS` that a browser sent from
  another origin is refused with `403` `origin_not_allowed`; MCP over HTTP
  checks the origin on every method, `GET` included, since a `GET` there opens
  an event stream and an MCP session; a request carrying neither
  `Sec-Fetch-Site` nor `Origin`, as a program sends it, passes;
- a request other than `GET`, `HEAD`, or `OPTIONS` that carries a body not
  declared as `application/json` is refused with `415`
  `unsupported_media_type`, before the body is read.

The checks refuse a state-changing request that a page from another site, open
in the operator's browser, sends as a form or a script, and a request to a
domain re-bound to Officer's address. Loopback is the network boundary.
Binding a non-loopback address is a deliberate operator decision, and clients
that reach it by a name or address other than loopback need that name in
`PIT_OFFICER_ALLOWED_HOSTS`.

## HTTP address

The default binds loopback with an OS-assigned free port, so the address is not
known until the listener is up. Use `pit-officer dashboard` to discover it. The
container image overrides this to `0.0.0.0:8787` so a fixed, mapped port can be
reached from the host.

## Allowed hosts

`serve` answers a request only when its `Host` names an allowed host:
`localhost`, `127.0.0.1`, and `::1` always, plus the names in
`PIT_OFFICER_ALLOWED_HOSTS`. Add a name when clients reach Officer by another
one - a container service name, `host.docker.internal`, or the address of a
widened bind. A request to any other name, the dashboard's included, answers
`403` with code `host_not_allowed`.

The value is a comma-separated list, each name trimmed of surrounding
whitespace. A name is an IP address - IPv6 without brackets or zone - or an
ASCII DNS name: labels of letters, digits, `-`, and `_` joined by single dots,
the last label not a number. A name with a port, a wildcard, or brackets, an
empty entry, and any other name fail the start of `serve`, `dashboard`, and
`healthcheck`. Unset or blank, the variable adds no name. It has no flag.

A name matches the request's host exactly and case-insensitively, an IP
address in its canonical form; the port is not checked.

## Daily realized P&L reset

The Accounts and single-account pages configure the local daily realized P&L
reset: HH:mm, explicit IANA timezone, enabled state, and an end after N successful
runs or at a UTC datetime (or no end). SQLite retains one job definition and progress.
The schedule affects every stored account, including accounts hidden in
single-account mode. Only standalone operators can change it. Manual
reset beside account P&L retains positions/history and active kill switches.
Failed/interrupted work requires explicit retry or skip. Failures, skipped
boundaries and interruptions do not count as successful runs. A running callback
may finish after the end instant, but a new one cannot start after it. A repeated
DST minute runs once; a missing daily minute is skipped. The task skips boundaries
missed while stopped or more than one minute late instead of erasing later P&L.

The standalone task `reset_realized_account_pnl` takes empty arguments `{}`.
Each account commits independently, including from unset or halted realized
P&L. Active accounts use the serialized Engine operation for manual reset.
For an archived account the task resets stored realized P&L to zero without
loading the account into the Engine. It checks status under the engine gate,
so a concurrent archive does not skip the boundary. Both paths contribute to
the job result counts with the same audit and retry rules. The result carries
selected, applied, already-recorded and failed counts and duration. The audit
provides per-account evidence. Existing blocks remain in effect. Newly raised
Engine blocks are persisted.

A successful reset atomically persists the account snapshot, audit and receipt
identified by run ID and live account identity. Retry preserves later fills of
completed accounts. Rename retains receipts; deleting and recreating an account
does not. A crash after Engine effects but before persistence remains uncertain;
the node fail-stops on post-Engine persistence failure.

General settings backups carry definitions and counters; account/group backups
carry receipts with current account codes. Exporting or restoring job progress
with receipts requires those accounts in `accounts_groups` in the same selected
scope. This dependency is validated, never automatically expanded. Settings-only
operations without such progress retain their normal scope. Restored receipts
replace evidence with each overwritten account snapshot; insert-missing preserves
both snapshot and receipts for existing accounts. The local owner stops and joins
before restore, database reset and close, and validates restored definitions
before commit. Agent principals cannot mutate or recover the schedule. MCP exposes
only its read operation.

Custom hosts use the native Go contract in
[`framework/scheduler`](https://pkg.go.dev/go.openpit.dev/officer/framework/scheduler).
They explicitly supply schedule authority; an account-restricted host supplies its
restrictive scope. Standalone authority covers every stored account in both modes.

## SQLite path

The on-disk path of the database. The container image sets it to
`/data/pit-officer.db` and maps `/data` to a named volume. The path also decides
where the runtime-state file goes - see below. A release build opens this path
directly. A non-release build uses it as the release path and derives its own
file as described next.

## Non-release builds

Only the official image for a version tag is a release build. `edge`, `dev`,
local builds and local images are non-release builds. Non-release `serve`
refuses to start without a valid build commit. See the
[development notes](development.md#building-without-just) for how builds set it.

An explicit `-sqlite-path` argument turns off the isolation described in this
section: the build opens that exact file, even the release database, asks for no
database choice and deletes no other build's files. See
[Choose a database when running the binary](quickstart.md#choose-a-database-when-running-the-binary).

Without that argument, a non-release build uses
`<sqlite path>.non-release-<commit>` for its own database and never changes the
release database. The configured SQLite path must be a plain file path:
`:memory:`, `file:` URIs and paths with query parameters are refused. The
build's own path must be a regular file; a symlink
or another file type is refused with `is not a regular file (links and other
file types are refused): remove that path before starting`. A hard link or
mount referring to the release file is refused with `is the release file
itself: remove that path before starting`.

On Windows, the database and backup directories must grant access only to the
account running Officer. SQLite sidecars and backup snapshots inherit directory
permissions when created.

Run only one Officer per data directory at a time. Officer takes an
exclusive OS lock before loading the database. A second instance on the same
database fails at startup. A database with multiple hard links is refused, and
on Windows so is such a sidecar; remove the other links or replace the file with
a copy. Mount the data directory into a container, never the database file
alone: the journal and the lock live beside it. Connect clients to the running
HTTP API or its
`/mcp` endpoint. On Unix leave the hidden `.<database>.officer-lock` file in
place. The OS releases ownership on exit, even after a crash. Other SQLite
clients can still access the database. Writes wait up to five seconds for
an ordinary SQLite lock before returning an internal error.

At startup, non-release
`serve` deletes every `<sqlite path>.non-release-*` entry except its own file
and its SQLite sidecars. These files hold stored secrets. Starting `serve` of
another commit deletes the copies of other commits, even the copy of a build
that is still running. A release build opens only the configured path and
deletes no copies.

When its own file is absent, non-release `serve` shows a database choice before
sign-in, behind the panel's usual host, origin and JSON-body checks. The panel
shows a permanent NON-RELEASE banner: in the sidebar footer, Service included,
and on top of the screens without the sidebar, such as the database choice,
the first-run setup and sign-in. The first screen offers:

- **Copy the release database**, available only when that file exists; without
  it the option is shown disabled. Stop the release
  build before choosing it: the copy reads the release file, and the running
  release's writes can fail while it does. Officer takes a read-only snapshot
  through SQLite's backup API into a temporary file, migrates the copy and
  disables every trading connection before publishing it as this build's file.
- **Start with an empty database**. Officer creates an empty migrated database,
  then opens the normal first-run setup.

The data directory's filesystem must support hard links: Officer publishes
the prepared database by a hard link. An existing own file is reused and skips
the choice. To show the choice again, stop the build and delete its own file
and its SQLite sidecars: `<sqlite path>.non-release-<commit>`,
`<sqlite path>.non-release-<commit>-wal`,
`<sqlite path>.non-release-<commit>-shm` and
`<sqlite path>.non-release-<commit>-journal`.
The data is disposable, may be corrupted and transfers neither to a release
nor to the next commit. A release build will not see orders it sends. Enabling
trading requires a separate panel confirmation; see [Trading](api.md#trading).

For what answers before the database choice is ready, see
[Mount points](api.md#mount-points).

For non-release archive restrictions and restore summaries, see
[Backups](api.md#backups).

## Runtime library path

The OpenPit SDK loads its native runtime once, at process start: the library
`OPENPIT_RUNTIME_LIBRARY_PATH` names, or the runtime embedded in the SDK when the
variable is unset. Nothing later in the process can change it, so set the
variable in the environment that starts `pit-officer`.

`-runtime-library-path` checks the library the SDK loaded. When the flag is
set, `serve` trims surrounding whitespace and cleans the path before comparing
it to the loaded library's path. For example, `/a/b/` matches `/a/b`. A mismatch
prevents startup and reports both paths. The container image leaves both unset.

With `OPENPIT_RUNTIME_LIBRARY_PATH` unset, the SDK extracts its embedded runtime
into the OS user cache directory, or into `OPENPIT_RUNTIME_CACHE_DIR` when that
is set. The container image sets it to `/tmp/openpit-runtime` because its user
has no home directory. A container with a read-only root filesystem needs `/tmp`
writable and executable, as `docker-compose.yml` mounts it.

## Browser launch

`serve` opens the dashboard in the default browser once the listener is up.
Opening is best-effort and runs off the startup path: a headless host or a
missing opener is logged as a warning and never fails `serve`.

Set `PIT_OFFICER_OPEN_BROWSER` to `false`, `0`, `no`, or `off` (case-insensitive,
surrounding whitespace ignored) to suppress it. Any other value, including an
empty one, leaves the default in place. The `-open-browser` flag overrides the
environment in both directions - `-open-browser=false` suppresses, a bare
`-open-browser` forces it on.

`docker-compose.yml` sets `PIT_OFFICER_OPEN_BROWSER: "false"` because a
container has no browser to open. When `serve` restarts itself on an operator's
request it re-executes with `-open-browser=false`, so a restart does not open a
second tab.

`pit-officer dashboard` opens the browser too, and has its own `-no-open` flag
for printing the URLs without opening anything. That flag belongs to
`dashboard`; it is not accepted by `serve`.

## Master key

`PIT_OFFICER_MASTER_KEY` and `PIT_OFFICER_MASTER_KEY_FILE` supply the key that
seals stored secrets at rest. The value is exactly 32 bytes in standard base64,
in the variable itself or in the named file. Officer never generates, stores, or
recovers it; the operator supplies it whole. The access tokens and the panel
password hash (see Authorization) are stored secrets too, sealed like the
others.

The key has no command-line flag of its own, deliberately: process arguments are
visible to other local processes. Only the _path_ to a key file is a flag.

If both sources are configured they must carry the same key, and a configured
source that cannot be read or parsed is a startup error. Officer refuses to
start rather than silently running unencrypted.

An approval signing private key is a stored secret like the others: sealed
under the master key when one is configured, and in the clear without one.
Approval signing is off on a fresh Officer. To turn it on, generate or import a
signing key on the Signing Keys screen and switch on "Require signature on
approval and attestation envelopes".

Startup resolves to one of five states:

- **Unsealed database, no key** - trading and market-data credentials, the
  access tokens and an approval signing private key are stored as plaintext.
  This is the default.
- **Unsealed database, key supplied** - the database is sealed, then vacuumed.
  When sealing re-sealed at least one stored secret value, an empty credential
  not counted, Officer logs that previously stored secrets must be considered
  exposed and should be reissued: they were on disk in the clear, and sealing
  cannot undo that.
- **Sealed database, matching key** - Officer starts with stored secrets
  sealed. If an earlier sealing never recorded its vacuum, the database is
  vacuumed first, and Officer logs the same warning when that sealing
  re-sealed at least one stored secret value.
- **Sealed database, no key** - Officer refuses to start.
- **Sealed database, wrong key** - Officer refuses to start.

> **The key is not recoverable.** There is no escrow, no recovery code, and no
> way to open a sealed database without the exact key that sealed it. Lose the
> key and Officer will never open that database again - not only the sealed
> secrets, the whole store. Keep a copy of the key somewhere other than the
> machine holding the database, and be sure you can restore it before you seal
> anything.

## Migrations and upgrades

Officer migrates stored data, including databases and backup archives, from one
released version to the next, never within a version. Data from an unreleased
build is recreated, not migrated to another build. Back up before every
upgrade, and regularly, from Service > Database > Database backup > Export in
the panel.

Before a release build migrates an existing database, it writes a SQLite copy
`<database>.pre-migration-<UTC stamp>` beside it. If the copy cannot be written,
Officer does not migrate and exits with an error naming the copy path.
Non-release builds and new databases take no copy. Officer never deletes a
copy; the panel lists copies for download and deletion. The volume must
support hard links.

There is no migration back. An earlier release does not refuse a database that a
newer one has used: it may fail to start, or it ignores what only the newer one
stores, such as archived accounts and short-sale proceeds. To go back, start the
earlier release on a new, empty database and restore there the backup made
before the upgrade. If Officer exits during that restore, start it again and
check that the accounts are there. Leave the newer database as it is: it is the
way forward again. For Docker, see
[Upgrade Officer](quickstart.md#upgrade-officer).

Startup refuses a database whose shared and application migration records
disagree, either because it was
created before the application tables existed or because its first start was
interrupted. That database must be recreated.

## Runtime-state file

`serve` binds its listener before its address is knowable by anyone else, so it
publishes what it bound: a file named `officer-runtime.json` for a release build
or `officer-runtime.non-release.json` for a non-release build, written beside
the configured SQLite path, holding the bound address, the client-reachable
URL, the process id, and an RFC 3339 start timestamp. It is written atomically - a temp
file in the same directory, renamed into place - so a reader never sees a
partial file, and it is removed when `serve` shuts down.

`dashboard` and `healthcheck` derive the same path from the same configuration
and build kind and read it to find the live instance. Release commands do not
read non-release state, and non-release commands do not read release state.
They open no store and no engine.

The path is derived from the database path, not from the address, so these three
commands agree only when they share configuration. Run them from the same
working directory, or give all three the same `PIT_OFFICER_SQLITE_PATH` /
`-sqlite-path`. `dashboard` reports that `serve` does not appear to be running
when the file is absent; `healthcheck` falls back to the configured address.
