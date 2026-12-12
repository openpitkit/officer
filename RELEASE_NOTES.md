<!-- release-version: 0.5.0 -->
Adds short sales up to a limit you set for each account and asset. Money from a short sale is kept apart and cannot pay for other purchases until you buy the position back. Positions show unrealized P&L, and an account that gets blocked raises an alert in the panel that names the reason.

- Spot trading connections for Kraken and Bitget, and market data from Bitget. The trading connections have not been checked against the live venues yet: start with small orders and compare each fill with the venue.
- A limit on repeated orders that refuses identical ones sent within a time window you choose.
- Archived accounts that keep their history, balances and limits and accept no new orders. Archive one over REST or, once you allow it, through an agent; the panel shows and filters them.
- More for AI agents over MCP: reading positions and market quotes, sending the operator a message, and blocking an account once you allow it.
- A page on [what Officer does not know](https://github.com/openpitkit/officer/blob/v0.5.0/docs/limitations.md), to read before trading real money.

### Breaking changes

- `pit-officer mcp` is removed. Connect agents to `/mcp` on the running Officer.
- After the upgrade agents can send paper orders and messages to the operator: `send_paper_order` and `notify_operator` are on by default. Turn them off in MCP access if you do not want that. A command you switched off yourself in 0.4 stays off.
- The API no longer takes trading provider `test`: Execution Simulator is now `execution`, and its refusal codes begin with `execution_`, not `test_`. Saved connections are converted.
- REST and MCP writes that name an asset need `missingAsset`: `reject` refuses an unknown asset, `create` registers it. This covers adjustments, account and group currencies, limits set for an asset, and instrument mappings. Without it they answer 422.
- Officer locks its database, and a second instance on the same file fails at startup. In a container, mount the whole data directory, not the database file alone.
- Custom Go hosts and panel library users have more to change: see "Custom hosts and web clients" below.

## Upgrade from 0.4

Export a backup in the panel first: Service > Database > Database backup > Export. On its first start 0.5.0 updates the database and leaves a copy of the old one beside it, named `<database>.pre-migration-<UTC stamp>`. To go back to 0.4, start it on a new, empty volume or data directory and restore there the backup you made in 0.4, never on the data 0.5 has used: 0.4 does not refuse that data, but it may not start on it, or it ignores what only 0.5 stores, such as short proceeds and archived accounts. Changes made after the upgrade are not in the backup. See [Upgrade Officer](https://github.com/openpitkit/officer/blob/v0.5.0/docs/quickstart.md#upgrade-officer).

The new mutating MCP command `notify_operator` starts enabled on upgrade. Agents can send labelled plain-text messages to the operator. To disable this command, turn it off in MCP access. `send_paper_order` also starts enabled now, unless you turned it off yourself in 0.4.

A new password takes 12 to 256 characters with a letter and a digit. Your current password keeps working.

Agents now connect to `/mcp` on the running process; `pit-officer mcp` and `App.RunMCPStdio` are removed. A custom MCP `Source` must implement `BlockAccount`. The reset job result carries counts; per-account evidence is in the audit.

Officer takes an exclusive OS lock on the database; a second instance fails at startup. Databases with multiple hard links are refused. Remove the other links or replace the database with a copy of the file. Mount the data directory into a container, including the journal and lock, rather than the database file alone.

A stop or a restart no longer fails when a request is still running after 10 seconds: Officer logs a warning, closes the connection and goes on. An adjustment is now recorded even when its caller disconnects first; that used to stop Officer with an error.

A client that disconnects right after its change was saved no longer leaves it half done. The change keeps its audit record. The engine knows a renamed account or group by its new code at once, where it used to keep the old one until a restart. A position limit or a P&L bound takes effect, where it used to be undone and the counters of the rate limits started again from zero. A new account gets its initial settings, a trading connection keeps the account's access in single-account mode, a manual price reaches the running market data, and an alert reaches the panel with its delivery recorded.

### Short sales

A position limit takes a second ceiling, **Max short position** (`maxShort`): how far below zero sales may take the position, open orders included. A limit carries either ceiling or both. In any barrier mode it lifts only the check of the asset's holdings, while the settlement side of the sale still follows the funds limit mode. Within one barrier mode the smaller ceiling bounds the sale, and each mode acts on its own: with `maxPosition` 20 in `reject` and `maxShort` 10 in `review_with_hold`, a sale of 10 from flat passes, 11 waits for review and 21 is refused. An asset without `maxShort` keeps its holdings check.

Filled shorts are accounted for differently in every funds limit mode, Accounting without blocking included:

- The money from the part of a sale below zero no longer joins free money. Positions shows it as short proceeds, and it does not pay for other buys.
- Buying back the part of an open short that the asset's positive incoming amount, usually from open buys, does not cover yet is not refused for funds; only the rest needs money, under the funds limit mode.
- An open buy-back holds its whole cost, and releases no proceeds until it fills. Free money can go negative meanwhile, even for a profitable buy-back, and after a losing one. While it is negative in a currency, a sale that opens or extends a short settled in that currency triggers `short_sale_restriction` under the funds limit mode.
- A payment received in the shorted asset for another trade covers the short like a purchase and releases the matching share of proceeds; fee rebates and released proceeds received in that asset, and trades of instruments settled in their own asset, release proceeds only when they close the short completely.

Short-sale proceeds now retain the engine-published cost in account currency through restarts, rebuilds and archive restores. Unknown cost stays unknown, and a known zero stays zero.

Officer does not reconstruct proceeds for shorts opened by an earlier version, including those restored from an earlier version's archive, and changes no balance on its own: the money of those sales stays in free money. Reconcile such shorts with adjustments: set the short proceeds and lower the currency's free balance by the same amount.

A `PUT` of a position limit replaces the whole limit, so a body with only `maxPosition` removes a stored `maxShort`. A body with neither ceiling is refused with `422` `validation` and the detail `position_limit requires at least max_position or max_short: invalid`. Responses always carry both ceilings, an unset one as `""`.

An agent, and a tighten-only online restore, cannot add, raise or remove `maxShort`; both can keep or lower it. Such a restore now also cannot raise or remove `maxPosition`, even when no limit has a `maxShort`.

An adjustment can set or change short proceeds in the request field `shortProceeds`, one currency per request, as an absolute amount or a delta; the engine decides whether it is valid. Agents are refused, and `null` counts as absent. Operators can state the cost of the whole resulting amount with `shortProceeds.costBasis`; use delta `"0"` to change only the cost. A cost with absolute zero is refused. Positions shows the cost of proceeds that are not in the account currency, an unknown one as unknown, and both of its editors take it. The answer and the history list the engine's movements as `{currency, delta, result, costBasis}`. Accepted results always include the named currency, including a zero change. In both Positions editors, any adjustment that ends in a server error, a network error or an unreadable answer is now shown as an unknown outcome, and Positions and the history are read again. An accepted result stays on the page when that read removes the row it was made from.

An adjustment without an average entry price that empties a position or turns it from long to short, or back, now drops the old price. It used to stay with the new side, or return with the next position in that asset, and the next closing trade booked P&L from it. With an adjustment that turns a position over, send the entry price of the new side: without it the next reduction can stop the account P&L with `missing_cost_basis`. The account currency gets 1 by itself if it had a price.

An execution that leaves a position without an average entry price, for example a purchase whose currency has no quote, now clears the stored one too. Positions used to show unrealized P&L against the old price. Restarts and direct restores preserve the stored average of a halted open position.

An online restore that leaves an open position without an average entry price, and does not halt its P&L, now takes the price from the running engine too, by rebuilding the engine. A sale after such a restore used to book P&L from the old price until the next restart. Realized P&L that the restored position does not have now also leaves the running engine.

A restore seeds the balances it wrote, and those of accounts it reactivated, into an isolated engine before it commits, and is refused if the engine does not take them. An online restore that changes active short proceeds, including only their cost, or clears the average entry price or P&L halt of an open position and leaves neither, checks every active balance of the resulting state, then rebuilds the engine. Under tighten-only rights it is refused if any rate limit was stored before. See [Backups](https://github.com/openpitkit/officer/blob/v0.5.0/docs/api.md#backups).

### Blocks and missing quotes

The texts about a block now say what it leaves in place: orders already sent stay at the venue, can still fill and must be cancelled there. A blocked account refuses every new order, including one that closes a position. Nothing about the block itself has changed.

A P&L calculation stopped by a missing quote now says what to do: add the pair to a source under Market data, restart the feeds, wait for its quote, then use adjustments to restore all lost average entry prices and short proceeds costs, then halted position realized P&L. Reset account realized P&L next if its own calculation has stopped, then unblock the account last if the stop blocked it. The Positions row and the details of the blocked account name the pairs that have no quote now. When you set a P&L bound, the panel names the assets held on the covered accounts that have no quote to the account currency.

Read-time unrealized P&L includes counted foreign proceeds. Balance rows name missing quote assets through `unrealizedPnlMissingQuotes`.

### Account currency and realized P&L

A currency edit is no longer refused because of the account's realized P&L or because its calculation has stopped. When an edit of an account, group or default currency changes the currency an account's P&L is counted in, that P&L starts again from 0, and the audit keeps the previous value and the reason of the stop. Open positions, balances, active orders and P&L bounds still refuse the change. An agent is refused an edit that would reset a P&L.

### Alerts on blocked accounts

Every active account with a block of its own now has an open alert, whoever set the block: a loss limit, the operator, an agent or Officer itself. It names the reason and closes by itself when the block is gone. Accounts blocked before the upgrade get theirs at the first start. A block of an account group raises none.

An order whose placement got no answer is cancelled in Officer after two minutes if the venue does not know it. When the venue shows such an order later, live or filled, Officer now blocks the account, and the reason names the order and its state at the venue. Correct the balances before unblocking. This used to be only a line in the log.

### Execution replaces Execution Simulator

Execution is now the one provider that fills orders inside Officer. It works in paper and live, by quantity and by volume. The upgrade converts saved Execution Simulator connections, and a restore converts those in a 0.4 backup: they keep their ids, names, rules and access, and stay in paper mode. Their venue identities and venue order ids stay as they were.

The API no longer takes provider `test`; such a connection now reads as `execution`. Order refusal codes and their diagnostics that began with `test_` now begin with `execution_`. The names of the policy tools and addresses do not change.

A rule can now carry a commission: a percent of each trade's value, in the quote currency, on top of the order's amount. By default there is none. The examples in the panel and the guide now use stocks. See [Execution](https://github.com/openpitkit/officer/blob/v0.5.0/docs/test_trading.md).

### Adjustments under a used id

A repeat and a corrected amount under the same `id` used to get the same answer. The answer to a correction is still 409 `conflict`, but its message now names each differing field with the recorded and the sent value.

Two adjustments sent at once under one `id` used to stop Officer. Now the second waits for the first and gets 409 once the first is recorded.

### What no check covers

[What Officer does not know](https://github.com/openpitkit/officer/blob/v0.5.0/docs/limitations.md) is a new page: orders from outside Officer, the price of market buys, what each limit does not count, settlement dates, splits and dividends. The panel says the same where you enter the value.

One check has changed: a market buy given as a quantity now needs and reserves the ask when the ask is higher than the mark price plus 15%. Its fill could cost more than the reserve before.

### Number fields

Number fields in the panel no longer change what you type or paste. Typing `1.234,50` used to leave `1.23450`, and typing `1e3` left `13`. The text now stays, the field says what to type, and the form is not sent until you correct it. A decimal comma is refused, not converted to a point. Only the thin group spaces of a number copied from the panel are removed.

### MCP access page

Every command on the MCP access page now has a plain-language name and a description in every panel language, where most used to show the server's English. The descriptions say what an agent is always refused, such as creating an account or giving access to a trading connection.

The switches now follow the server. After the first change on the page they used to stand still until Refresh: another operator's change did not show, nor did a change that Officer saved but answered with an error.

The MCP access card on the dashboard now says how many commands are enabled, how many of them change data and whether paper and real trading are allowed, and opens into what the agent can see and change. The page shows the same groups, which fold, and has a search and filters. Commands that an agent is always refused are marked "operator only".

### Page width, P&L and disabled connections

Accounts, Assets, Policies and Audit now use the full width of the window, like Orders and Positions. In single-account mode, P&L on the Account, Positions and Audit pages drops the zeros at the end of its fraction: `12.50` now reads `12.5`. A disabled trading connection now has a red badge. Assets moved to the lower part of the menu, between Market data and Service. In tables, a number and its unit no longer end up on different lines.

### Decimals in tables

The new **Decimals** menu above a table sets how many digits after the point the panel's tables show: all of them, or from 0 to 28. Extra digits are cut, never rounded: with 4, `1.23456` reads `1.2345` and `1.5` reads `1.5000`. **Hide trailing zeros** leaves `1.5` even then. One choice covers orders, trades, positions and their history, accounts, policies, market data and audit, and the browser remembers it. By default every digit stays. Forms, order details, filters, CSV files, the API and MCP keep the full value.

### Links and video guides

The About dialog and the welcome screen no longer link to the issue tracker and discussions. The "Order review" video now stands beside the choice of the funds limit mode, in the first setup and in the limit dialog. The long explanations on the welcome screen, in the choice of the funds limit mode, in the policy dialogs, in the choice of a price source, in the order form and on the MCP access page are now short, and each links to its "How it works" article on the site, in the panel's language. What an operator risks with a choice is still said in the panel. 21 new videos stand beside the controls they explain, in English with captions in every panel language. The unrealized and total P&L policies now open a video on stopping on a loss that is still open.

### Custom hosts and web clients

- Officer now builds on OpenPit SDK 0.13.0, 0.4 used 0.12.0. A host that calls the SDK itself has its own changes to make: see [Upgrading from 0.12 to 0.13](https://github.com/openpitkit/pit/wiki/API-Compatibility#upgrading-from-012-to-013).
- `trading.NewRuntime` takes one more required argument, a `BlockSink`, which blocks the account when a venue shows an order that Officer gave up. A custom node gets the alerts on blocked accounts when it implements `node.AccountBlockObserverHost`. An alert producer that follows a state reads its open events with `alerts.Service.Open` and closes them with `Complete`. See [Alerts](https://github.com/openpitkit/officer/blob/v0.5.0/docs/alerts.md).
- Panel library: `PositionLimit` and `PolicyPositionValues` gain `maxShort`, always present beside `maxPosition`. `NumberStepper` and `NumberRangeFilter` keep a refused text in the field, marked invalid with a message, and pass it to `onChange` (`onMinChange`, `onMaxChange`), where a refused edit used to be reverted and a decimal comma converted to a point. A host must validate the value before it uses it. `NumberStepper` now honours the parent's `aria-invalid`, which it used to ignore. The scalar form of `realizedPnlResult` is gone. The library needs an Officer of the same version.
- Panel library: the built-in reference pages fail to render outside a `ReferencePageContext.Provider`. Wrap them in it: pass `openReferencePageFeatures` to keep every control, or your own rules, with `false` for a feature your host does not offer. See [the panel library guide](https://github.com/openpitkit/officer/blob/v0.5.0/web/README.md).
- Panel library: the `assets` menu entry is now in the `footer` section, not in `primary`. A host that lists menu sections itself finds it there.
- `RealmStore.SetAccountCurrency` and `SetGroupCurrency` take a `store.CurrencyChange` and commit the currency, the P&L resets and the audit records of one edit in one transaction.
- `domain.LimitPosition`: `MaxPosition` is optional and `MaxShort` is new. `RealmStore.PutPositionLimit` and `ListPositionLimits` store an unset ceiling as `NULL` and keep at least one. Position rows of a format 7 archive omit an unset ceiling.
- Store connectors: `store.AccountAdjustmentPersistence` loses `UpsertBalance` and `DeleteBalance`, and `store.BalanceKey` is gone. The store applies the accepted outcome of the adjustment itself.
- `domain.Balance`, `backup.Balance` and `domain.AdjustmentOutcomeAccepted` carry a slice of proceeds and no longer compare with `==`, nor do structs holding them by value, such as `store.BalanceListRow`, `httpapi.BalanceDTO` and `httpapi.AdjustmentAcceptedDTO`. Compare their contents.
- REST and MCP: balance proceeds and accepted proceeds results now carry `costBasis`, empty when unknown and `"0"` for a known zero. Handle the new `unrealizedPnlMissingQuotes` array and the always-present `accountArchived` boolean in balance rows, true when the account is archived. Positions CSV exports end with `short_proceeds`, the REST JSON array or an empty cell when there are none.
- Installing a balance seed check is mandatory for a host that restores backups: `RestoreOptions.CheckBalanceSeed`, or the new option `node.WithBalanceSeedCheck` of a local node. A restore that needs the check is refused without it: one that writes balances or changes an account status and, online, one that changes active short proceeds, or clears the average entry price or P&L halt of an open position and leaves neither, while any active balance remains. The check gets the balances the restore wrote, those of accounts it reactivated and, for such an online restore, every active balance of the resulting state. It is not called for an empty set. `backuprestore.FirstPartyOptions` installs a check that builds an isolated OpenPit instance for a non-empty set. See [Development](https://github.com/openpitkit/officer/blob/v0.5.0/docs/development.md).
- `RealmStore` implements an atomic `RotateSigningKey` and the journal reads `GetOrderState` and `GetOrderWithSubmitMode`. Execution report attestors receive `ReportOrder` and `Mode` instead of the full order history. Custom signers prepare one signing identity per operation with `Prepare`. See [Signing and journal contracts](https://github.com/openpitkit/officer/blob/v0.5.0/docs/development.md#signing-and-journal-contracts).
- Panel library: replace `createOrder` with `submitOrder`, pass the submission mode explicitly and load details by ID. Key generation and import return key metadata only; `exportPublicKey` exports the active key.
- A host that replaces a built-in MCP command under the same name now sees the panel's name and description for it on the MCP access page instead of its own. The panel also keeps the built-in command's group and "operator only" mark. Override `command.<name>.title` and `command.<name>.description` of the `mcp` namespace in each language, after i18next is initialized: `registerLocaleResources("en", "mcp", { command: { health: { title, description } } })`.
- An MCP command the panel does not know goes to the last group, "Other commands", on the dashboard card and on the MCP access page, with the title and description the host gave it. Give it a title: the card shows only that. "Paper trading" and "Real trading" on the card read whether `send_paper_order` and `send_live_order` are enabled. When one is not, but an unknown command that changes data is, the card says nothing about that kind of trading, since the unknown command may send such orders. Give a command that sends orders a name of its own and `Mutating: true`, or the card can say "off" while an agent trades.
- The provider name `execution` belongs to Officer now. Give a provider of your own under that name another one before the upgrade, in its saved connections too. A connection of your own provider named `test` is converted, at the upgrade and when a backup is restored, only when it is a paper one with an execution policy whose venue identity is `test:` and 22 more characters.
- Trading providers and order destinations now carry a required `volumeOrders` flag in the API. Set `VolumeOrders` on a provider of your own that takes orders sized in the quote asset; otherwise the panel offers quantity only. A backend of your own behind the panel library must return the flag, or the panel reports an error.
- The panel library now rejects incomplete execution receipts, inconsistent account blocks and adjustment outcomes, and unknown record sources. Supply required flags as JSON booleans: a missing flag no longer reads as false for stale quotes, trading permissions, signing or account blocks.
- Event reproduction includes only the blocks from the attested result. Keep the live execution report response for per-asset balance changes.
- REST and MCP: only list rows carry `positionCount`. A single account or group read no longer answers a fixed zero, and a group read counts the returned members in `accountCount`. Write responses omit both counts.
- The three REST currency edits require the `currency` member. An omitted or null one, which used to clear the currency, answers `422` `validation`; an empty string still clears it.
- Before the first fill, `submitted`, `accepted` and `committed` reports may repeat in any order. After a partial fill, all three answer `409` `conflict`. Moving a symbol mapping to another asset pair or removing it answers `409` `trading_mapping_pending` while a venue has not acknowledged an active order that uses it. An unknown `source` in the order list filter answers `422` `validation`.
