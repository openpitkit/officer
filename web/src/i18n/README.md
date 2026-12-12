# i18n

Internationalization for the Pit Officer SPA, built on
[react-i18next](https://react.i18next.com/). The bundled SPA ships `en`, `ru`,
`zh-CN`, `es`, and `pt-BR` catalogs and exposes registration seams for framework
consumers that add their own locale namespaces.

## How it is wired

- `initOfficerI18n()` in `index.ts` explicitly initializes i18next with the
  React binding and the browser language detector.
  **Resources are discovered by glob** -
  `import.meta.glob('./locales/**/*.json', { eager: true })` - and folded into
  `{ [locale]: { [namespace]: json } }` from each path
  `./locales/<locale>/<namespace>.json`. Adding a namespace or language file
  needs **no edit** to `index.ts`.
- Framework consumers can call `registerLocaleResources(locale, namespace,
  catalog)` or `registerLocaleResourceMap(resources)` after initializing
  i18next. The helper uses `addResourceBundle` with deep merge and overwrite, so
  extensions can add namespaces or intentionally replace keys after init.
- `locales.ts` is the built-in supported-locale list (`{ code, endonym }`). External
  consumers can pair `registerLocale({ code, endonym })` with
  `registerLocaleResources` to add a language at runtime; the built-in constants
  `DEFAULT_LOCALE`, `LOCALES`, and `LOCALE_CODES` stay unchanged.
- `LocaleProvider.tsx` mirrors the active language onto `<html lang>`, the same
  way `theme/ThemeProvider` mirrors the palette. Detection and persistence are
  owned by the detector (localStorage key `pit-officer-lang`); a manual choice
  in the switcher overrides auto-detection on the next load.
- `format.ts` holds locale-aware formatting helpers.

## Framework seams

Importing `@openpit/officer-web` initializes and registers nothing. Call
`initOfficerI18n()` once for the panel's catalogs and language detector, or
initialize the shared i18next in the host, before calling
`registerOfficerDefaults` or registering resources. Register resources before
rendering components that read the new namespace. Resource registration
throws if i18next is not initialized.

The frontend auth predicate is intentionally rendering-only. It mirrors the
backend authorizer conceptually, but only hides navigation, routes, pages, and
actions in the browser; backend execution remains guarded server-side.

## Conventions

### Namespaces

One namespace per area, named after the page/feature (`service`, `accounts`,
`policies`, …). Shared chrome - generic verbs, placeholders, the language
switcher - lives in `common` (the default namespace). Components opt into an
area namespace with `useTranslation("<area>")` and reach `common` with a second
`useTranslation()`.

### Key naming

Hierarchical and human-meaningful, grouped by UI region, e.g.
`api.openApiDocs`, `database.unreachable`. Keys describe the slot, not the
English wording, so a reworded string keeps its key.

### Formatting - use `format.ts`, not raw `toLocale*` / `new Date()`

Render dates and counts through `formatDate` / `formatTime` / `formatDateTime`
/ `formatNumber`. They bind `Intl` formatters to the active UI language and
update live with the switcher.

Render API decimals (prices, quantities, P&L) through `formatDecimal`. It uses
narrow no-break spaces for digit groups and `.` for the decimal point and
preserves every digit in every locale. Never pass API decimals through `Number`.

A table passes the operator's choice of shown digits as `decimals`, read from
`useDisplayPreferences()`: extra digits are cut, never rounded. Where a table
shows a decimal without digit groups, `shownDigits` applies the same choice.
Dialogs, edit fields, and exports show the full value.

## The cross-layer vocabulary rule (must follow)

`api/vocabulary.ts` defines **domain identifiers** - `POLICIES`, `SCOPES`, and
kinds like `rate_limit`, `broker`, `max_orders`. These are byte-identical
cross-layer constants shared with the Go domain, the SQL data, and the
REST/MCP JSON. **They MUST NEVER be translated, re-cased, or renamed.**

Only their *display labels* become translation keys: `POLICY_LABELS`,
`SCOPE_LABELS`, and the `label` / `description` / `hint` fields of
`POLICY_CATALOG`. The intended approach is a `domain` namespace keyed **by
identifier**, e.g.

```jsonc
// locales/en/domain.json
{
  "policy": { "rate_limit": { "label": "Rate limit", "description": "…" } },
  "scope": { "broker": "Broker" }
}
```

looked up as `t("domain:policy.rate_limit.label")` with the raw `rate_limit`
identifier still flowing unchanged through the wire and the catalog maps.

`vocabulary.ts` and its consumers are not migrated yet; this section records
the intended approach.

## Lint guardrail

`web/eslint.config.js` enables `i18next/no-literal-string` at **"warn"** while
pages are being migrated. Un-migrated files are expected to warn; once the
warnings reach zero the rule becomes **"error"**. `Service.tsx` produces no
`no-literal-string` warnings and is the template to copy.
