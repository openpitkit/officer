# Upgrade from 0.5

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
