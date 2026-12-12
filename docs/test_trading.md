# Execution

## What it is

Execution (provider `execution`) fills orders inside Officer, in paper or live
mode. It needs no keys and sends nothing to an external venue. Orders take the
ordinary send path and fill according to the connection's execution policy,
using current quotes. Use it to check hypotheses, a strategy's algorithm or an
AI agent without a venue account.

A live Execution connection asks for the same confirmations and permissions as
any live connection, while nothing leaves Officer. The examples below use
paper mode. In live mode, send with `POST /orders/send-live` or
`send_live_order`, which ships disabled.

The read tool `get_test_execution_policy` starts enabled. It returns the
policy of an Execution connection. A connection without this capability
returns `execution_policy_unsupported`. To withhold the rules from an agent,
disable the read tool with `PUT /mcp-access/get_test_execution_policy` and
the body `{"enabled": false}`. Keep `set_test_execution_policy` disabled
and manage the policy through REST or the panel. The trading catalogue
still exposes the `executionPolicy` flag.

## Setup from an empty Officer

Start Officer and finish its first-run setup as described in the
[quickstart](quickstart.md). The examples use multi-account mode; see
[Single-account mode](api.md#single-account-mode) for that mode's behavior.

REST paths below are relative to `/api/v1` unless a full mount path is shown.
Authentication and the panel mirror are described in
[Mount points](api.md#mount-points). Replace `CONNECTION_ID`, `ACCOUNT_CODE` and
`INSTANCE_ID` with the saved connection ID, account code and market-data
instance ID. Replace `ORDER_ID` with a fresh order ID for each new order; it is
not a credential.

The operator prepares the following before an agent sends orders:

1. Create a dedicated account, or a dedicated account group and its member
   accounts. Set the account currency and fund the account with paper balances.
   The scenarios below use `AAPL/USD`. Create the account with
   `POST /accounts?missingAsset=create`:

   ```json
   {"code": "ACCOUNT_CODE", "currency": "USD"}
   ```

   Fund it before trading setup with
   `POST /accounts/ACCOUNT_CODE/adjustments?missingAccount=reject&missingAsset=create`:

   ```json
   {
     "type": "deposit",
     "asset": "USD",
     "balance": {"mode": "absolute", "value": "100000"}
   }
   ```

   Both calls answer `201`.
   An account may access both paper and live connections and any provider kinds.
   Effective access includes its group grants and disabled connections. A change
   that creates mixed paper/live access publishes a warning naming the account;
   the panel also shows the current warning beside its venue-access count and
   in its access dialog. A change that takes an account from fewer than two to
   at least two live connections publishes a `multiple_live_connections` alert.
   While it has two or more, the panel notes that they share the account's
   balance and limits in Officer. Acknowledgement changes no grants or orders.
   Check the destination mode before sending an order.
2. Create a disabled connection with provider `execution`, mode `paper` and
   empty credentials. Save its returned `connection.id`.
3. Add an execution rule for base `AAPL`, quote `USD`, or use masks such as
   `*/USD`. Execution needs no external symbol mapping.
4. Grant the account, or its group, access to that connection.
5. Configure a market-data source with fresh bid and ask for the pair. In the
   panel, select **Add source** > **Mock**, label it `Synthetic quotes` and
   enable it. Mock supplies synthetic market data for demos and local testing;
   it does not connect to an external venue. Add an enabled instrument with
   external symbol `AAPL/USD`, base asset `AAPL`, quote asset `USD` and an empty
   manual price, then select **Restart feeds**.

   Over REST, create the source with `POST /market-data/instances`:

   ```json
   {"provider": "mock", "label": "Synthetic quotes", "enabled": true}
   ```

   It answers `201`; save `instance.id` as `INSTANCE_ID`. Add the instrument
   with `PUT /market-data/instances/INSTANCE_ID/instruments?missingAsset=create`:

   ```json
   {
     "externalSymbol": "AAPL/USD",
     "baseAsset": "AAPL",
     "quoteAsset": "USD",
     "manualPrice": "",
     "enabled": true
   }
   ```

   Call `POST /market-data/restart`, then read `GET /market-data`. Find the
   instance and instrument in `marketData.instances[].instruments[]` and read
   its `quote`, including `bid`, `ask`, `mark` and `asOf`. Mock prices are
   synthetic and move; read the served quote before comparing a fill. Another
   source that supplies fresh bid and ask works through the same quote path.

   Keep exactly one enabled direct market-data instrument row for `AAPL/USD`,
   disable extra rows or instances, then restart feeds. Direct records take
   precedence over inverse records; an inverse is considered only when no direct
   record exists. Several direct records refuse with `execution_quote_ambiguous`,
   even if one arrived later. Count instrument rows, not just instances. A manual
   mark alone does not supply bid or ask for market execution.
6. Save an execution policy as described below, then enable the connection.
   On a non-release build,
   `PUT /api/v1/trading/connections/CONNECTION_ID/enabled` with
   `{"enabled": true}` answers `403` `non_release_confirmation_required`.
   In the panel, select **Enable trading** in the warning dialog. The panel
   mirror call is
   `PUT /app/api/v1/trading/connections/CONNECTION_ID/enabled`:

   ```json
   {"enabled": true, "nonReleaseConfirmed": true}
   ```

   It answers `200`. Wait until `GET /trading` shows `state: "running"` for
   the connection in `trading.connections[]`. For a release build, follow
   [Trading](api.md#trading); release enablement was not run here. Setup is an
   operator action: enabling MCP tools does not let the agent create or enable
   this connection or grant access.

Create the connection with `POST /trading/connections`:

```json
{
  "provider": "execution",
  "label": "Strategy test",
  "mode": "paper",
  "credentials": {},
  "enabled": false
}
```

Execution connections use the policy's symbol masks directly, without a
trading instrument mapping. Market-data sources still need their own mappings.

Grant access with `PUT /trading/connections/CONNECTION_ID/access`:

```json
{"account": "ACCOUNT_CODE"}
```

In single-account mode, creation and enabling retain the normal automatic scope
grant, including when it creates mixed paper/live access. If warning publication
or delivery fails after persistence, `trading_access_notification_failed` says
the access change was saved. Review the current access and alerts before retrying.

### From the panel

- Open **Trading connections** > **Add trading connection** > **Execution**.
  Enter a label and choose **Paper** or **Live**; there are no key fields.
- On the connection card, open **Execution rules**, select **Add rule**, fill
  the rule and select **Save**. **Saved revision** shows the saved revision
  number. A refused save shows the server error inside this editor, just above
  **Add rule** and **Save**; the saved revision is not advanced by validation
  refusal.
- Select **Check connection**. A successful check answers: "Check passed:
  execution reaches no venue and needs no keys." This checks the connection;
  it does not demonstrate that an order has a matching rule and a usable quote.

Use **Delete trading connection** on the card to remove a connection with no
venue-order history, enabled or not. The confirmation removes its credentials,
instruments, execution policy and access grants. A connection referenced by any
venue order is retained so its order history remains readable. The equivalent
API operation is `DELETE /trading/connections/CONNECTION_ID`.

## The execution policy

A new connection has revision `"1"` and an explicitly empty `rules: []`.
An order under that policy is refused with `execution_policy_no_match`.

### Masks and selection

Each rule has separate `mask.baseAsset` and `mask.quoteAsset` masks, matched
against Officer asset codes. Matching is case-sensitive and covers the whole
code. Only `*` is a wildcard meaning any sequence; every other character is
literal.

Examples: `*` matches all codes, `AAPL` matches only `AAPL`, and `USD*` matches
`USD`, `USDT` and `USDC`.

For example, an `execute` rule with base `AAPL`, quote `USD`, variant `normal`,
and another `execute` rule with base `A*`, quote `USD`, variant `best`, both
match `AAPL/USD`. The first rule wins and uses `normal`. Reversing the rules
selects `best`. Rules are checked from top to bottom; use **Higher priority**
and **Lower priority** in the panel, then **Save**, to change their order.
No match refuses the order as an unknown symbol with
`execution_policy_no_match`.

### Modes

- `execute` fills the full quantity once.
- `split` requires `fills: 2` or `fills: 3`. The incoming quantity string's
  decimal precision, including trailing zeros, sets the splitting unit.
  `1.00` splits into `0.50 + 0.50`, or `0.34 + 0.33 + 0.33`. With three fills,
  `1` and `0.02` refuse with `execution_split_unrepresentable`. The whole plan
  must be representable before any fill; all fills use one price snapshot.
- `reject_even` executes the first new order in this mode, refuses the second
  with `execution_policy_even_rejected`, and repeats. The counter is shared by all
  `reject_even` rules, accounts and instruments of one connection and saved
  revision in one runtime. It counts new accepted request keys in this mode,
  not trades or orders in other modes. Retries, lookups, no-match,
  invalid quantities and missing asset identities do not advance it. An odd
  request that reaches price selection but lacks a quote side does count.
  Every successful policy replacement, even an identical one, and every
  runtime restart start a new sequence with the first order.
- `rest` keeps the order open. A finite wait uses
  `wait: {"kind":"finite","seconds":10}`; `seconds` must be an integer from
  `1` to `9223372036` inclusive. It fills no earlier than acceptance plus the
  delay, selecting the quote at that later time. An infinite wait uses
  `wait: {"kind":"infinite"}` without `seconds`, `priceVariant` or
  `commissionPercent`. It never executes automatically.

Finite waits register an ordinary `Once` job of application kind
`test_execution` on Officer's shared scheduler, with a deadline of acceptance
time plus `seconds`. The worker checks deadlines once per second and executes
due jobs sequentially; execution can be later when other jobs are ahead of it,
but never earlier. Only an execution ID is persisted. Its live order
handler is withdrawn on cancellation or a runtime stop. A job whose order
book no longer exists records a skipped occurrence with reason
`test_order_unavailable`; it never reconstructs or executes an order. There is
no timer or goroutine per order and no separate scheduling queue.

### Prices and the send path

`priceVariant` is required for `execute`, `split`, `reject_even` and finite
`rest`. For market orders:

| Variant | Buy | Sell |
| --- | --- | --- |
| `normal` | Ask | Bid |
| `best` | Bid | Ask |
| `worst` | Ask | Bid |

`normal` and `worst` intentionally coincide. A limit order always fills at its
own `price`, for every variant, even without a quote; this provider does not
wait for the market to cross a limit price. Immediate modes select the price
once before the first fill; finite `rest` selects it at the deadline.

Orders use the ordinary check, hold and send path. Set
`destination.route: {}`. Check the destination's `volumeOrders` flag before
choosing the amount kind.

- Use `amountKind: "quantity"` for units of the base asset.
- Use `amountKind: "volume"` for an amount in the quote asset. Execution
  divides it by the absolute execution price and rounds the quantity down at
  the last decimal place it can hold, so the cost never exceeds the amount.
  For example, 1,000 USD at a limit of 200 USD per share buys 5 AAPL, and at
  187.43 it buys 5.3353251880702128794750040014 AAPL. There is no lot-size
  rounding. Whatever the fills do not spend is released with the last fill.

A zero price, an overflow or a quantity that rounds down to zero fails with
`execution_volume_quantity_invalid`. For a split, the derived quantity supplies
the splitting unit. The last fill takes no more than the amount left after the
earlier fills, so it can be a few units smaller than an even split.

An immediate market order by volume needs a usable price before submission. A
missing quote side, a zero price or an amount that cannot be sized at that
price stops the request with `422` before it creates an order, reserves funds
or advances the `reject_even` sequence. Execution reads the price
again when it fills. A resting order uses the price at its execution deadline.
A limit order by volume with a zero limit price is rejected by the pre-trade
check and reserves nothing.

### Commission

A rule can carry `commissionPercent`, a decimal string: the percent of a
trade's value charged on every fill, in the quote asset. `"0.1"` means 0.1%.
Without it, or with `"0"`, fills carry no commission.

```json
{
  "mask": {"baseAsset": "AAPL", "quoteAsset": "USD"},
  "mode": "execute",
  "priceVariant": "normal",
  "commissionPercent": "0.1"
}
```

Under this rule, a buy of 1,000 USD at a limit of 200 USD fills 5 AAPL. The
trade is worth 5 x 200 = 1,000 USD, and its commission is 1 USD.

The commission is not reserved and comes on top of the order's amount. An
order that spends all free money leaves the quote balance below zero by the
commission: with 1,000 USD free, the buy above ends at 5 AAPL and -1 USD.

A `split` charges each fill on its own value. A buy of `1.00` AAPL at 101 in
three fills of 0.34, 0.33 and 0.33 pays 0.03434, 0.03333 and 0.03333 USD.

The value must be a plain decimal from 0 to 100 with at most 26 decimal
places. A value with a minus sign, a value above 100, an exponent such as
`1e-1`, an empty string, a JSON number and `null` are refused at
`/rules/N/commissionPercent`. An infinite `rest` never fills, so it refuses
the member with any value.

### Revisions and errors

`PUT /trading/connections/{id}/test-policy` replaces the entire list. Every
successful write returns `connection`, `revision` as a decimal string, and
exactly the saved `rules`; even an unchanged list advances the revision.
`rules` is required, cannot be `null`, and can be `[]`. Existing resting orders
keep the policy snapshot they accepted.

An invalid policy leaves the saved state unchanged. REST semantic validation
answers Problem Details; for the two policy MCP tools, `isError: true` carries
the same public error body in `structuredContent`, including validation
`pointer` and `constraint`. Pointers start at `/rules`, not `/policy/rules`.
Both operations return `409` with `execution_policy_unsupported` when the
registered provider has no execution policy. If the provider cannot be
resolved, the code is `trading_provider_unavailable`. See [Errors](api.md#errors).

## Step by step over MCP

The operator enables `set_test_execution_policy` by name; it mutates state and
ships disabled. `send_paper_order` ships enabled; an operator who turned it off
enables it the same way. Call `PUT /mcp-access/set_test_execution_policy` with
this body:

```json
{"enabled": true}
```

The call answers `200`. By default, the MCP `grant_trading_access` tool returns
a tool error saying it is disabled by the operator in the Pit Officer panel.
Even when enabled, it returns `loosening_refused`; the operator grants access
during setup. See
[Trading](api.md#trading). Read tools ship enabled. Follow
[MCP tools](api.md#mcp-tools) for this rule. MCP calls below show the `name` and
`arguments` passed to `tools/call`, not a complete JSON-RPC envelope.

### Read the policy

```json
{
  "name": "get_test_execution_policy",
  "arguments": {"connection": "CONNECTION_ID"}
}
```

REST equivalent: `GET /trading/connections/CONNECTION_ID/test-policy`, no body.
Before any policy save, the result is:

```json
{"connection": "CONNECTION_ID", "revision": "1", "rules": []}
```

### Set worst, then send

```json
{
  "name": "set_test_execution_policy",
  "arguments": {
    "connection": "CONNECTION_ID",
    "policy": {
      "rules": [{
        "mask": {"baseAsset": "AAPL", "quoteAsset": "USD"},
        "mode": "execute",
        "priceVariant": "worst"
      }]
    }
  }
}
```

For this and each subsequent policy set, the REST equivalent is
`PUT /trading/connections/CONNECTION_ID/test-policy` with exactly the object
inside `arguments.policy` as the body. MCP success returns the saved state in
`structuredContent`; the REST response carries that same state.

Send a market quantity order:

```json
{
  "name": "send_paper_order",
  "arguments": {
    "id": "ORDER_ID",
    "account": "ACCOUNT_CODE",
    "baseAsset": "AAPL",
    "quoteAsset": "USD",
    "side": "buy",
    "amountKind": "quantity",
    "amountValue": "1.00",
    "destination": {"connection": "CONNECTION_ID", "route": {}}
  }
}
```

REST equivalent: `POST /orders/send-paper` with `arguments` as the body.
Neither this endpoint nor `send_paper_order` takes `missingAccount`: the account
must already exist and have access to the connection. An unknown account answers
`403` `forbidden` and is not created, even with `?missingAccount=create`.

The numeric examples use bid `99` and ask `101` from the controlled fixture;
they are not promised Mock prices. With these fresh quotes, this worst buy
fills at `101` and a worst sell fills at `99`. With Mock or any live source,
read the served quote before comparing a fill.
The initial send result's `venueSend.status: "acknowledged"` is an
acknowledgement, not proof that the fill has been applied. Read the order.

### Set best

```json
{
  "name": "set_test_execution_policy",
  "arguments": {
    "connection": "CONNECTION_ID",
    "policy": {
      "rules": [{
        "mask": {"baseAsset": "AAPL", "quoteAsset": "USD"},
        "mode": "execute",
        "priceVariant": "best"
      }]
    }
  }
}
```

Send the same quantity request with a new order ID. With bid `99` and ask
`101`, a best buy fills at `99` and a best sell fills at `101`, as shown in
the price table. Quotes must still be fresh when execution selects them.

### Reject every second order

```json
{
  "name": "set_test_execution_policy",
  "arguments": {
    "connection": "CONNECTION_ID",
    "policy": {
      "rules": [{
        "mask": {"baseAsset": "AAPL", "quoteAsset": "USD"},
        "mode": "reject_even",
        "priceVariant": "normal"
      }]
    }
  }
}
```

Send two new quantity orders with distinct IDs and usable quotes. The first
fills once. The second has `venueSend.status: "refused"` and
`venueSend.refusal.code: "execution_policy_even_rejected"`, and creates no trade.
Do not save the policy between those sends: a save restarts the sequence.

### Rest for ten seconds

```json
{
  "name": "set_test_execution_policy",
  "arguments": {
    "connection": "CONNECTION_ID",
    "policy": {
      "rules": [{
        "mask": {"baseAsset": "AAPL", "quoteAsset": "USD"},
        "mode": "rest",
        "priceVariant": "normal",
        "wait": {"kind": "finite", "seconds": 10}
      }]
    }
  }
}
```

Send another new quantity order. It stays open without trades until the wait
expires, then uses the quote available at execution time. Saving `execute`
with variant `best` while it waits affects new orders; the resting order
still uses its saved finite wait and `normal` variant.

### Read orders, trades and account state

Read the submitted order with MCP `get_order`, using the submitted order ID.
REST equivalent: `GET /orders/ORDER_ID`. Both reads expose `order.status` and
`trades`; REST also returns `events`. Complete execution reaches `filled`. For
account-wide
reads, use the ordinary `list_orders`, `list_trades` and `list_accounts` tools
and their documented [list filters](api.md#list-tools).

REST equivalents are `GET /orders?account=ACCOUNT_CODE&limit=1000`,
`GET /trades?account=ACCOUNT_CODE&limit=1000`, and `GET /accounts?limit=1000`.
Read `GET /accounts/ACCOUNT_CODE` for the account and
`GET /balances?account=ACCOUNT_CODE&limit=1000` for its balances and positions.

## Failure paths

For an immediate missing-side example, use an `execute` market order with
variant `best` and a current mark-only quote. The send result still has an
approval verdict; inspect `venueSend`, not just that verdict or MCP `isError`.
These are selected fields from the send result:

```json
{
  "venueSend": {
    "status": "refused",
    "refusal": {
      "code": "execution_quote_side_missing",
      "baseAsset": "AAPL",
      "quoteAsset": "USD",
      "ruleIndexes": [0]
    }
  }
}
```

The REST send answers `201` for this accepted send result; through MCP the
result is in `structuredContent` and is not a tool error. The full refusal also
carries a human-readable `message`; `error` and `venueOrder` are members of
`venueSend`, not of the top-level send result.
Read the order until it is `cancelled`: its `trades` is `[]`, and accounting
does not gain a fill.

For a delayed failure, set the ten-second finite `rest` rule, send an order,
then remove the instrument row before the deadline with
`DELETE /market-data/instances/INSTANCE_ID/instruments?externalSymbol=AAPL%2FUSD`
and call `POST /market-data/restart`. The initial send is acknowledged.
At the deadline the order is cancelled without a trade. Read
`GET /trading`, or MCP `get_trading` with empty arguments, and find the
connection's `diagnostics` entry with these selected machine-readable fields:

```json
{"code": "execution_quote_missing", "instrument": "AAPL/USD"}
```

The diagnostic identifies `AAPL/USD` in `instrument`. Read
`GET /orders/ORDER_ID` for the ordinary final state; selected fields are:

```json
{"order": {"status": "cancelled"}, "trades": []}
```

The delayed reason is in connection diagnostics, not the order history.
Held and incoming amounts are released; balances and positions receive no
trade. A quote that becomes stale during the wait similarly refuses with
`execution_quote_stale`. There is no automatic retry on the next quote.

To continue testing, add the instrument row again with
`PUT /market-data/instances/INSTANCE_ID/instruments?missingAsset=create` and
the setup body, then call `POST /market-data/restart`.

## Waits and restarts

Resting orders and finite timers live only in the trading runtime's local
book. Any runtime restart loses that book. On the next reconciliation, old
open orders are cancelled, with the remaining quantity released and no
invented fill. Finite waits do not resume. Previously applied fills and their
accounting remain; a partially applied split keeps its existing trades and
cancels only the remainder. This reconciliation also runs for a disabled
connection with open orders.

An infinite rest has no individual cancel operation: the ordinary manual
cancel refuses a connection-managed order with `venue_order_managed`.
New quotes and policy saves do not end it. Restarting the process, a connection
change that restarts trading, or a database restore loses the runtime book.
Stopping without starting again leaves the last stored open status visible
until reconciliation runs. The operator then sees `cancelled`, no new trades
for the lost remainder, and released reservations.

## Reading P&L

The engine remains authoritative for reservations, accounting and P&L.
Execution supplies ordinary fills; the connector does not calculate balances
or P&L itself. Read `GET /balances?account=ACCOUNT_CODE&limit=1000` for
`available`, `held`, `incoming`, `averageEntryPrice`, `realizedPnl` and
`accountCurrency`. `GET /accounts/ACCOUNT_CODE` and MCP `list_accounts` expose
the ordinary account `pnl`. An opening buy changes the position and its entry
price while preserving realized P&L, unless its fill carries a commission.
The commission enters realized P&L at once: the buy in
[Commission](#commission) leaves AAPL with a realized P&L of -1 USD. For the
same reason account P&L stops at the first buy, not only at the first sale,
when the account has no currency or the quote currency has no rate to it.

The price variant changes the fill price and therefore the engine's cost
basis and later realized result. With bid `99`, ask `101` and unchanged
quotes, the tested one-unit worst buy/sell round trip realizes `-2`. After that
round trip, `GET /balances?account=ACCOUNT_CODE&limit=1000` shows the AAPL row
with `"realizedPnl": "-2.00"` and `"available": "0.00"`. In the same account,
the following one-unit best buy/sell round trip brings cumulative realized P&L
back to `0`. The AAPL row is then no longer listed; only USD remains.
`GET /accounts/ACCOUNT_CODE` shows `"pnl": "0.00"`. Read the stored balances
and trades to inspect the result rather than treating an acknowledgement as
accounting.

The position rows of `GET /balances` and MCP `list_balances` carry
`unrealizedPnl` in the account currency, or `unrealizedPnlHaltReason` when
it cannot be computed. A halt is not zero. Officer computes this snapshot at
request time by the SDK rule from holdings and the engine-resolved mark;
a later order may see a newer quote. `updatedAt` stays the holdings timestamp.
Cash rows carry neither field. Account reads do not add an unrealized total.

## Forward testing only

This version executes against the currently applied quotes and local time.
It has no historical data, historical loader or replay. A finite delay is a
live wait, not a step through historical time.

## What historical backtesting would need

Historical backtesting would need an ordered replay of market events, orders
and timers through the same quote path; controlled time consistent with quote
freshness and execution waits; and reproducible engine and limit behavior.
This version defines no historical backtesting API or delivery date.
