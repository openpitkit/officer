# What Officer does not know

Officer checks an order against its own books and the limits you set. It does
not know or check what is listed here.

## The venue account

- Officer tracks only the orders sent through it. Orders and positions the venue
  account has from elsewhere are not imported and count in no limit.
- Officer does not cancel orders at a venue. Cancel them there. For an order you
  sent yourself, record the cancellation in Officer only after the venue has
  confirmed it: recording it releases the reserve at once, and while the order
  still trades there, the same money can pay for another one.
- Margin requirements are not checked, nor is whether shares can be borrowed for
  a short sale.

## Market orders

- Officer checks a market buy given as a quantity, and reserves the money for
  it, at the mark price plus 15%, or at the ask if the ask is higher. An account
  with 1,100 USD lacks funds for 10 shares at a mark of 101 and an ask of 102:
  the order needs 1,161.50 USD. The funds check mode decides what happens then.
  A limit order needs the money for its own price.
- An order size limit cannot value a market order given in the other unit. It is
  refused with `order_value_calculation_failed` when a max notional applies and
  the order is given as a quantity, or a max quantity applies and it is given as
  a volume. Send a limit order instead.

## Limits

- **Order size.** The order price is not compared with the market: a sale of 0.1
  BTC at 6,550 instead of 65,500 passes. Each order counts on its own; the limit
  does not see the total of several orders.
- **Order rate.** The `asset` and `account_asset` scopes count the settlement
  asset of an order, not the traded one: a limit on BTC does not stop BTC/USD
  orders. The window of the `broker` and `asset` scopes is fixed: a limit of 5
  per 10 seconds can let up to 10 orders through in a row around its end.
- **P&L.** Realized P&L includes the commission reported with a fill. Venue fees
  that are not tied to an order, such as those of Alpaca, are booked later as
  account adjustments: they change the balance, and P&L does not count them as a
  cost. OpenAlgo reports no commission, and eToro reports none on sells, so their
  P&L does not include it. OpenAlgo fills are recorded only when the order ends.

## The calendar of the market

- **Settlement dates.** A bought asset and the proceeds of a sale are available
  as soon as the fill is recorded, whatever date the venue settles them on. The
  proceeds of a short sale are the exception: they pay for no other buy.
- **Splits.** A split changes neither the quantity nor the average entry price
  in Officer. Correct the position yourself.
- **Dividends** and other payments reach the balance only as the adjustments you
  record.
