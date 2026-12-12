# Upgrade from 0.5

## Breaking change for panel passwords

Officer now rejects spaces and other whitespace anywhere in an existing
panel password, even when it matches the stored password. This blocks login,
changing the password and switching to no token.

- **Before upgrading**, change an affected password in **Service > Security >
  Panel password > Change…**. Choose a password without whitespace.
- **After upgrading**, select **Forgot the password?** on the login screen
  and request a recovery code. Read it from the server's standard error
  (the terminal running `pit-officer serve` or the Docker container log).
  Enter the single-use code within 15 minutes and set a new password without
  whitespace. This ends other panel sessions and leaves both tokens unchanged.
  See [Panel password recovery](docs/configuration.md#authorization).

## Breaking changes for custom Go hosts

The methods below that returned only `error` now return `(row, error)`. Five
`node.Node` methods previously returned `(marketdata.Sink, error)` and
now return `(row, marketdata.Sink, error)`. The arguments are unchanged.

Update implementations, adapters and test doubles to return the stored row
captured before the write lock is released. Callers can use that row directly
or discard it with `_`. Keep handling the replacement sink where present.

| Interface | Methods | New results |
| --- | --- | --- |
| `backend.ControlPlane` | `BlockAccount`, `UnblockAccount`, `SetAccountStatus`, `SetAccountGroup`, `SetAccountCurrency`, `SetAccountNotes` | `(domain.Account, error)` |
| `mcp.Source` | `BlockAccount`, `SetAccountStatus`, `SetAccountCurrency` | `(domain.Account, error)` |
| `node.Node` | `SetAccountBlocked`, `SetAccountGroup`, `SetAccountCurrency`, `SetAccountNotes` | `(domain.Account, error)` |
| `backend.ControlPlane`, `node.Node` | `SetGroupBlocked`, `SetGroupCurrency`, `SetGroupNotes` | `(domain.AccountGroup, error)` |
| `node.Node` | `SetAccountArchived` | `(domain.Account, marketdata.Sink, error)` |
| `node.Node` | `PutRateLimit` | `(domain.LimitRate, marketdata.Sink, error)` |
| `node.Node` | `PutOrderSizeLimit` | `(domain.LimitOrderSize, marketdata.Sink, error)` |
| `node.Node` | `PutPositionLimit` | `(domain.LimitPosition, marketdata.Sink, error)` |
| `node.Node` | `PutSpotFundsPnlBoundsLimit` | `(domain.LimitSpotFundsPnlBounds, marketdata.Sink, error)` |
| `node.Node` | `SetSpotFundsLimitMode` | `(domain.LimitSpotFundsLimitMode, error)` |

## Panel library and market data

Panel library: `ReferencePageFeatures` is a complete record. A host panel
that supplies its own rules must add `forceExecutionReport`, `apiDocs`,
`submitModePreference` and `mcpGuide` to compile. Set them to `{}` to keep
the present look and behaviour. With `false`, `forceExecutionReport` hides
execution reports on finished orders, `apiDocs` hides the REST documentation
link in the add-order dialog, `submitModePreference` stops remembering that
dialog's submit and venue modes, and `mcpGuide` hides the MCP video guide
above the empty order list. Without `submitModePreference`, a cloned order
whose venue submission the host panel denies opens with no submit mode chosen.

Binance Spot and Kraken Spot now leave unavailable ticker prices blank.
An empty book side no longer appears as zero, and a pair without recent
trades no longer produces a zero mark that distorts valuation and P&L.
When the symbol that supplied the latest price loses all three prices,
Officer withdraws both the direct quote and its synthetic inverse, if any.
