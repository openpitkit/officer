# Check an order and send it to Alpaca Paper

This walkthrough uses **Pit Officer 0.5.0**, an isolated Officer database and
a dedicated [Alpaca Paper account](https://docs.alpaca.markets/us/docs/paper-trading).
One small BTC/USD order should reach the paper broker. A larger one should
stop at the Officer order-size check. Both are simulations.

## Set up the route

Follow the [quickstart](quickstart.md) for Docker and first-run setup. To
reproduce this release, use the following command in place of its start
command. Free port 8787 first and use a new volume for this exercise.

```sh
docker run -d --name officer-paper-050 --restart unless-stopped -p 127.0.0.1:8787:8787 \
  -v officer-paper-050-data:/data \
  ghcr.io/openpitkit/officer:0.5.0
```

1. Open <http://127.0.0.1:8787/setup>. Choose multiple accounts, **Check
   funds**, encryption and authenticated access. Save the recovery material
   securely. Keep your operator token private. Use the local API reference
   at <http://127.0.0.1:8787/docs> for the calls below. Paths are relative
   to `/api/v1`. Send the REST token in `Authorization: Bearer <token>`.
2. In the panel, add assets `BTC` and `USD`, then an account called
   `paper-btc` with currency `USD`. Deposit 100,000 USD into its local
   ledger. This changes only Officer's test balance. Check the paper
   account's buying power separately.
3. Under **Trading connections**, create an **Alpaca** connection in
   **Paper** mode. Enter the key ID and secret for the paper account in
   Officer. Check the returned account identity, map the external symbol
   `BTC/USD` to base `BTC` and quote `USD`, and grant `paper-btc` access.
   Enable the connection and wait for it to be running. Use just one
   enabled paper destination on this account. Stop if the identity, mode
   or symbol differs.
4. Add an order-size limit with
   `PUT /limits/order-size?missingAsset=reject` and the following body. This
   cap applies to every account trading BTC as the base asset in this
   isolated installation.

```json
{
  "scope": "underlying_asset",
  "asset": "BTC",
  "mode": "reject",
  "maxQuantity": "0.001",
  "maxNotional": ""
}
```

A market-data feed supplies prices. Only a trading connection can send the
order and report fills. This example uses a limit price. Read the current
ask from the paper broker. Check that the asset is tradable, both example
sizes meet the broker's minimum and increment rules, and the proposed price
is a valid price increment. See [Alpaca crypto trading](https://docs.alpaca.markets/us/docs/crypto-trading).
A missing quote or an ineligible account means the example cannot run as
written.

## Evaluate without sending

Use `POST /orders/check`. The example price is illustrative. Replace it
in both requests with the same valid limit price at or above the observed
ask, within the test budget. Keep amounts and prices as decimal strings.

```json
{
  "account": "paper-btc",
  "baseAsset": "BTC",
  "quoteAsset": "USD",
  "side": "buy",
  "amountKind": "quantity",
  "amountValue": "0.0002",
  "price": "100000"
}
```

Expect `check.passed` to be true. Repeat with `amountValue` set to
`"0.002"`. Expect false and `order_qty_exceeds_limit`. Check the Orders
page and balances. Neither evaluation creates an order or reserves funds.
A passing check grants no approval for a later send.

## Send separately and verify both outcomes

Use `POST /orders/send-paper` once for the small order. It runs the checks
again. The destination below selects the sole enabled paper connection.
For this crypto limit buy, use good till cancelled.

```json
{
  "account": "paper-btc",
  "baseAsset": "BTC",
  "quoteAsset": "USD",
  "side": "buy",
  "amountKind": "quantity",
  "amountValue": "0.0002",
  "price": "100000",
  "destination": { "route": { "timeInForce": "gtc" } }
}
```

Save the response ID. An Officer verdict of `accept` means the order passed
risk checks. A separate `venueSend.status` of `acknowledged` means the paper
broker accepted it. Find that order in Alpaca Paper and follow
`GET /orders/{id}` until you see the fill and trade. A moving ask can leave
a limit order working. Check for an outstanding order before leaving the
exercise and cancel it at the paper broker if necessary.

Repeat the paper send once with only `amountValue` changed to `"0.002"`.
Expect a recorded order with verdict `reject`, reason
`order_qty_exceeds_limit`, no `venueSend` and no second order at Alpaca.
Both recorded outcomes can return HTTP 201. Open each ID in **Orders** to
compare the decisions and the venue link.

A `422` before recording means the request failed validation or a venue
pre-check. A `venueSend.status` of `refused` is a send-stage failure. Neither
proves that the size limit worked. If the result is `unknown`, reconcile the
order in both systems before considering another send. Stop the local
container with `docker stop officer-paper-050` after reconciliation.

## What the boundary covers

Officer checks the orders routed through it. Someone holding broker
credentials or a separate trading session can go directly to the broker.
Keep those credentials and the operator token away from the agent. Grant
only the MCP tools it needs. An external executor must require and verify
the signed approval for the exact order it sends.

A realized P&L lower bound of -100 USD in reject mode permits exactly
-100. A fill taking recorded realized P&L to -105 stands. The engine
blocks subsequent orders through Officer once it detects the breach.
Realized P&L alone excludes open losses. Unrealized and total bounds need
prices for the positions being valued. A block leaves positions and
working venue orders in place. Losses can exceed the threshold.

## Trading connections in 0.5.0

This table lists modes registered by the
[release](https://github.com/openpitkit/officer/blob/v0.5.0/internal/trading/providers.go).
A listed mode still needs a compatible account, credentials, site and
instrument. The walkthrough uses only the first row.

| Connection | Paper environment | Live mode |
| --- | --- | --- |
| Alpaca | Paper account and paper keys | Yes |
| Binance | Spot Testnet | Yes |
| Bitget | Demo trading with a demo key | Spot |
| Bybit | Global or EU testnet | Global |
| Coinbase Advanced Trade | Unavailable | Spot |
| eToro | Demo account | Yes |
| Interactive Brokers | Paper TWS or Gateway session and managed account | Yes |
| Kraken | Unavailable | Spot |
| OKX | Demo trading on the registration site | Yes |
| OpenAlgo | Analyzer mode | Live mode |
| Execution Simulator | Local simulation, no broker credentials | Unavailable |
| Execution | Local simulation, no broker credentials | Local simulation, no broker |
