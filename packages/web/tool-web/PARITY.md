status: done

# PARITY — packages/web/tool-web

DSH: `packages/web/tool-web` (`@deepseek-ai/dsh-tool-web` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-tool-web` → `*Plugin{}` (plugin name `tool-web`, inject
`['tools', 'web', 'systemPrompt', 'agents']`, Config = `search`/`fetch` + the two search bounds, the two
per-tool budgets, and `fetchMaxOutputChars`). Registers the Agent-scoped model-facing tools `web_search`
and `web_fetch`, each visible only while the web seam answers ready for the Agent's chat route.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` — `Plugin`, `Name`, `Inject`, `Config`/`ConfigSchema`, `assertPositiveInteger`, `apply` (search first, then fetch; the fetch registry is published to the search guidance) |
| `src/search.ts` | `search.go` — `WebSearchMaxResults`/`MaxQueries`/`SummaryMaxChars`, `ParseSearchArgs`, `FormatSearchOutput`, `PresentSearchCall`, `SearchMetaFromValue`, `SearchMetaFromResult`, `PresentSearchResult`, `runSearchQueries`, `mergeSearchResults`, `applyWebSearchTool` |
| `src/fetch.ts` | `fetch.go` + `markdown.go` — `ParseFetchArgs`, `FormatFetchOutput`, `PresentFetchCall`, `FetchMetaFromValue`, `FetchMetaFromResult`, `PresentFetchResult`, `renderBody`, `exceedsConversionDepth`, the `renderFetchOutput` memo, `applyWebFetchTool`; the turndown/gfm converter port |
| `src/readiness.ts` | `readiness.go` — `addWhenRouteReady` (route checks, credential/provider listeners, per-Agent answers) |
| `src/trust.ts` | `trust.go` — `ExternalWebContentNotice` |
| `tests/tool-web.spec.ts` | `search_test.go`, `fetch_test.go`, `markdown_test.go`, `plugin_test.go` (every case except the two that need the unported agent-loop testkit; see 未移植（非宿主行为）) |
| `tests/spill.spec.ts`, `tests/integration.spec.ts` | `integration_test.go` — real `web-fetch-http` backend over loopback HTTP, the real tool-call timeout policy, and the spill stack (`spill-local` + `spill-policy`) |
| `tests/load-path.spec.ts` | not applicable (see 未移植（非宿主行为）: it guards DSH's `unwrapExports` loader path) |
| `package.json` | `package.go` — `PackageName` |
| `locale/*.json`, `README*.md` | not ported (front-end metadata only) |

## Go API

- Row `@deepseek-ai/dsh-tool-web` → `*Plugin{}`; `ConfigSchema`.
- `SearchOutputValue`/`FetchOutputValue` are the seam's own types (`web.WebSearchResult`,
  `web.WebFetchResult`), so the canonical tool output value is byte-compatible with DSH's.
- Exported for reuse and tests: `ParseSearchArgs`, `FormatSearchOutput`, `PresentSearchCall`,
  `SearchMetaFromValue`, `SearchMetaFromResult`, `PresentSearchResult`, `ParseFetchArgs`,
  `FormatFetchOutput`, `PresentFetchCall`, `FetchMetaFromValue`, `FetchMetaFromResult`,
  `PresentFetchResult`.
- Conversion: `markdown.go` ports turndown 7.2.5 (options `headingStyle: 'atx'`,
  `codeBlockStyle: 'fenced'`, `bulletListMarker: '-'`) plus `@joplin/turndown-plugin-gfm`'s tables,
  strikethrough, highlighted code blocks and task-list items, and this package's
  `removeNonVisibleContent` / `tableCellWithoutSpanExpansion` / `tableRowWithoutSpanExpansion` rules.

## Deviations

1. **The HTML parser is `golang.org/x/net/html`, not domino.** Both build an HTML5 tree, which is what
   the table rules depend on (implied `tbody`, implicit cell structure). `testdata/turndown.json` holds
   99 fragments converted by the published turndown with the exact fetch.ts configuration
   (`tools/dshgolden/tool-web-turndown.mjs`), and `markdown_test.go` requires byte equality, so a parser
   or rule divergence fails the test rather than silently changing model-facing text.
2. **`AbortSignal` is `context.Context`.** `exec.Signal` is forwarded to the seam unchanged; a
   multi-query batch derives a cancelable child context (`context.WithCancel`) exactly where DSH composes
   an `AbortController` with `AbortSignal.any`.
3. **Readiness is synchronous.** `web.Readier.Ready` answers inline, so `addWhenRouteReady` sets an
   Agent's tool set before its `agent/created` announcement completes (DSH awaits an async check). The
   "newest check wins" and "drop an answer that settles after unload" behavior still hold (a check
   compares its entry identity before writing).
4. **A readiness check that fails before asking the provider is reported, not propagated.** DSH's async
   `agent/created` listener would reject the announcement; Go logs `tool-web: cannot update …` instead,
   because its check can only fail on the provider read (which is already reported as a warning).
5. **The per-Agent check map drops entries on `agent/disposed`.** DSH's is a `WeakMap` keyed by the
   Agent; Go holds a comparable interface key and releases it explicitly.
6. **The render memo is one entry, not a `WeakMap` per result.** DSH memoizes `(result, cap)` so the
   registry's twin `render`/`presentationMeta` calls convert one HTML body once; Go keys a single-entry
   cache on the result's JSON identity plus the cap, which collapses the same back-to-back pair.
7. **Empty optional source fields are absent, not empty.** `web.WebSearchSource` carries `omitempty`
   strings, so a provider that returns `title: ""` yields no `title` in the output value and the meta
   (DSH keeps the empty string). Display is identical: an empty title already falls back to the
   hostname.
8. **`GenericCallView.RawInput` is the title string.** DSH's `rawInput` is the joined query list /
   the URL; the Go card type stores it as `any` holding that string.
9. **Logger call shape.** DSH logs `(message, %o error)`; Go appends `": " + err.Error()` to the message
   (the kernel logger takes fields, not format arguments).

## 未移植

（无：本包的宿主行为全部移植。）

## 未移植（非宿主行为）

- `tests/load-path.spec.ts` — it asserts DSH's `cordis-plugin-loader` `unwrapExports` behavior for a
  namespace module (no default export). Go has no export-collapsing loader path, so the guard has no
  counterpart; `TestRegistersBothToolsByDefault` covers the property it protects (the row activates and
  its tools become visible).
- `tests/tool-web.spec.ts` cases that need `@deepseek-ai/dsh-agent-loop-testkit` and the tool testkit's
  `executeToolFixture` (a real agent loop driving steps, credential-store services, mock LLM adapters).
  The same assertions run through the real `tools` registry, `agents` registry, and session events in
  `plugin_test.go`; the "step started with the previous answer / a later request on another route"
  sequence and "keeps the newest answer when an older check settles later" need asynchronous readiness
  and an agent loop this build still lacks.
- `src/client/**` browser code, `*.tsx`, and `locale/*.json` front-end metadata.