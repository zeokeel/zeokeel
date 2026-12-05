status: done

# PARITY — packages/boot/plugin-market

DSH: `packages/boot/plugin-market` (`@deepseek-ai/dsh-plugin-market` v0.2.3-alpha.3). The Host
reader of the plugin market indexes a profile configures: it fetches and validates HTTP(S) and Git
indexes, searches them, annotates entries with the profile's installation facts, and reads entry
detail documents (locale `meta.detail`, README, or the repository README) with the images beside
them. The Web Discover page (`packages/client/ui-plugin-market`) and the `plugin_market` agent tool
are its two consumers. `boot/plugin-manager` keeps installation.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` — `PluginMarket` service (`Config`/`Options`, index list, per-URL documents/cache/last error, concurrent-read sharing, Remote registration, detail-image Fetch route, `plugin-market/changed`, disposal) |
| `src/index-url.ts` | `index_url.go` (`NormalizeIndexURL`: JS trim, WHATWG URL, `git+` sources with `?path=&ref=`) |
| `src/parse.ts` | `parse.go` (`ParseIndexBody`: strict UTF-8, BOM, JSON, format-1 validation) |
| `src/search.ts` | `search.go` (selection filters, fuzzy text matching, BM25+ ranking, sorts, paging) |
| `src/detail.ts` | `detail.go` (`DetailReader`, locations, `meta.detail`/README/repository README order, result cache, repository shorthands and web pages) |
| `src/detail-files.ts` | `detail_files.go` (npm file CDNs, GitHub/GitLab single-file APIs, clone reads) |
| `src/repository-cache.ts` | `repository_cache.go` (partial clones through the real `git` executable: fetch-on-read, default-branch and pinned reads, size limits, LRU eviction, concurrency, SSH fallback, cancellation) |
| `src/types.ts` | `types.go` |
| `src/error.ts` | `error.go` (`PluginMarketError` codes, `PluginMarketToolError`) |
| `src/tools.ts` | `tools.go` (the `plugin_market` tool row and its `list_indexes` / `list_plugins` / `plugin` actions) |
| `src/parse-thread.ts`, `src/worker.ts` | — (worker-thread plumbing; see Deviations) |
| `@deepseek-ai/hosted-git-info` 9 `fromUrl` | `hosted_git.go` (Go-only glue: hosted-repository shorthands and URLs) |
| `execa` `killDescendants` | `proc_unix.go`, `proc_windows.go` (Go-only glue: a stopped Git command's descendants die with it) |
| `@deepseek-ai/dsh-plugin-market-index` (`MarketIndex`, parse, `marketInstallTarget`) | `packages/util/plugin-market-index` (separate package; `MarketInstallTargetOf` is the install-target builder) |
| `@deepseek-ai/dsh-plugin-detail` | `packages/util/plugin-detail` |
| `package.json` | `package.go` (`PackageName`, rows `@deepseek-ai/dsh-plugin-market` → `&Plugin{}` and `@deepseek-ai/dsh-plugin-market/tools` → `&ToolsPlugin{}`) |
| `tests/configuration.spec.ts` | `configuration_test.go` — 2/2 cases (save through Settings without remounting, restore at restart) |
| `tests/market.spec.ts`, `tests/market-parse-failure.spec.ts` | `market_test.go` — 39 tests: Git and HTTP index reads, redirect refusal, installation status/compatibility/install targets, caching/sharing/refetch, fetch failures, encoding/JSON/format violations, source add/remove and events, `setIndexes` refusals, disposal, search filters/ranking/ordering/paging/pinning |
| `tests/parse.spec.ts` | `parse_test.go` — 2/2 cases (relative icon resolution, failure paths) |
| `tests/detail-reader.spec.ts` | `detail_reader_test.go` — 7/7 cases (manifest/shorthand/web-page repositories, `meta.detail` first, README last, declared-repository failure, result sharing/expiry, image paths) |
| `tests/detail-files.spec.ts` | `detail_files_test.go` — 3/3 cases (public single-file APIs, clone reads for private/API-less repositories, failed anonymous check) |
| `tests/detail-remote.spec.ts` | `detail_remote_test.go` — 4/4 cases (clone-cache requirement, version source and entry repository, unreadable-source mapping, the image route's statuses; like the spec, the service is driven in process rather than over a socket) |
| `tests/tools.spec.ts` | `tools_test.go` — 13 tests (>10 cases; the spec's table rows and the Go-only registration/cancellation cases) |
| `tests/repository-cache.spec.ts` | `repository_cache_test.go` — all 20 cases against real local Git repositories (pinned/default-branch reads, movable index refs, SSH fallback and its limits, README order, anonymous checks, network/denied/git-unavailable/stalled-Git classification, size limits, LRU eviction and staging cleanup, concurrent evictions, newline blobs, post-read eviction, cross-cache serialization, cancellation in the queue and at the shared file lock, cancellation/disposal, unfetchable contents, refetch after eviction). The spec's Node helper scripts are POSIX shell scripts, so the file is `!windows` |

Loader rows: `@deepseek-ai/dsh-plugin-market` → `&Plugin{}` (`inject` = `pluginManager`; binds its
Loader entry so `setIndexes` writes Settings under the row's id) and
`@deepseek-ai/dsh-plugin-market/tools` → `&ToolsPlugin{}` (`inject` = `tools`; registers
`plugin_market` only while `pluginMarket` is mounted). Service `pluginMarket` (`Key`).

Remote namespace `pluginMarket`: `listIndexes`, `search`, `readEntryDetail`, `setIndexes` (all
unary; names, parameters, reply shapes, error codes `plugin-market/invalid-index-url`,
`unknown-index`, `fetch-failed`, `invalid-index`, `invalid-query`, `settings-unavailable`,
`unknown-plugin`, `detail-unavailable` and their messages are DSH's verbatim). Event
`plugin-market/changed`. Fetch route `GET /api/plugin-market/detail-file` for images beside a
detail document.

Go API: `NewPluginMarket` is not exported; the row plus `Key`/`RemoteMethods(m)` are. Tests use the
Go-only seams of `marketOptions` (`transport`) and the unexported `fetch`/`now`/`deadline`/`readIndex`/`parse`
fields, which mirror DSH's test stubs of the global `fetch`, timers, `AbortSignal.timeout`,
`RepositoryCache.prototype.readIndex`, the parse Worker and `DetailReader.prototype`.

## 与 plugin-manager 的交互

The market never installs anything. It reads `pluginManager.listBundles()` and
`listVersionExemptions()` to annotate each listed plugin with its `installation` status and the
`install` target string (`name@version`, or `git+<repo>#<commit>&path:/<dir>`) that the Discover page
hands to `pluginManager.installBundle`, plus the `update` flag for a copy installed from a Git
commit. Installing, updating and removing belong to `plugin-manager`
(`packages/boot/plugin-manager/PARITY.md`).

## Deviations

（按"功能与前端交互对齐、内部用 Go 写法"；不改变 Remote 线名、参数、结果、事件或文案。）

- **Search engine**: DSH builds a MiniSearch 7 index. Go has no MiniSearch, so `search.go`
  reimplements the engine's semantics for the options DSH sets (per-field BM25+ k=1.2/b=0.7/d=0.5
  with field boosts, prefix weight 0.375, fuzzy weight 0.45 by distance, AND combination, matched-term
  quality factor). Ranking, ordering and paging cases are pinned against the DSH behaviour in
  `market_test.go`.
- **Parse Worker Thread**: `parse-thread.ts`/`worker.ts` move the JSON parse of a large index into a
  worker so the Host event loop stays free. Go parses synchronously inside the read's own goroutine
  (`parse.go`), so no Host work is blocked by another read; the worker protocol, its message
  validation and the `worker.cjs` build artifact have no counterpart. The parse result is identical.
- **Concurrency**: promises and `AbortSignal` become a mutex, a `sync.WaitGroup` for in-flight reads
  and `context` cancellation; `AbortSignal.timeout` becomes `context.WithTimeoutCause` carrying the
  same reason text.
- **JS and URL semantics** are reimplemented where they are observable: WHATWG URL parsing
  (`packages/util/plugin-market-index/whatwg_url.go`), `String.prototype.trim`'s whitespace set
  (`index_url.go`), `hosted-git-info` shorthands (`hosted_git.go`), and JS number formatting of the
  config schema.
- `indexes` is a `*cosmokit.Volatile`, as DSH's `Volatile` config field is: Settings and the Loader's
  `loader/volatile-update` event update the list without remounting the service.
- Git commands run through `os/exec` with the real `git` executable (no library reimplementation);
  a cancelled or disposed read kills the process group, as `execa`'s `killDescendants` does.
- HTTP: DSH's `fetch(url, { redirect: 'error' })` becomes a `net/http` client with redirects
  refused; the Go-only `transport` seam lets tests script responses.

## 按产品决定不做（C 类）

- **Installing, updating and removing a plugin** from the Discover page: HANDOFF §7 D6 — ZeoKeel runs
  source plugins only, so `pluginManager.installBundle`/`updateBundle`/`removeBundle` answer with
  DSH's own unsupported shapes (see `packages/boot/plugin-manager/PARITY.md`). The market produces
  the identical `install` target strings and `update` flags, so a client asks for exactly the spec
  DSH would ask for. User-visible consequence: the Discover tab lists, searches and reads plugin
  details from the configured indexes exactly as DSH does, but its Install/Update/Remove buttons end
  in DSH's "this build cannot install plugins" error instead of running pnpm.
- **`profileContext.packageManager`** (the installation's bundled pnpm) is absent for the same
  reason; nothing in this package reads it.

## 未移植（非宿主行为）

- `locale/*.json`：Discover 页的界面文案，随已发布前端产物提供；Host 只转发索引里自带的
  多语言标题/描述。
- `README*.md`、`tests/fixtures/**` 的浏览器侧素材、构建配置（`tsdown.config.ts`、`tsconfig*.json`）。

`src/parse-thread.ts`、`src/worker.ts`、发布的 `lib/worker.cjs` 与
`tests/parse-thread.spec.ts`、`tests/parse-worker.spec.ts`、`tests/built-worker.e2e.ts` 属
**实现方式偏差**（worker 线程/消息协议换成同步解析），见 Deviations；其可观察结果由
`parse_test.go` 与 `market_test.go` 的解析失败用例覆盖。
