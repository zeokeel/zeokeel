status: done

# PARITY — packages/session-query/session-query

DSH: `packages/session-query/session-query` (`@deepseek-ai/dsh-session-query`). A pure library: like DSH it registers no plugin row. The concrete `ctx.sessionQuery` provider is `session-query-sqlite`. The service key is `sessionquery.Key` (`sessionQuery`). `typert.remote-client.js` lists no `sessionQuery` methods, so there is no gateway work.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/config.ts` | `config.go` (defaults, the 17 `SESSION_QUERY_*` codes, `SessionQueryError` over `dsherror.HarnessError`) |
| `src/cursor.ts` | `cursor.go` |
| `src/types.ts` | `types.go` |
| `src/sources.ts` | `sources.go` |
| `src/list-metadata.ts` | `list_metadata.go` |
| `src/extraction.ts` | `extraction.go` |
| `src/documents.ts` | `documents.go` |
| `src/filters.ts` | `filters.go` |
| `src/tracing.ts` | `tracing.go` |
| `src/cold-read.ts` | `cold_read.go` |
| `src/corpus.ts` | `corpus.go` |
| `src/observation.ts` | `observation.go` |
| `src/index.ts` | `index.go` (`SessionQueryEngine`, `SearchBackend`, `Key`) |

## Deviations

- The DSH abstract class `SessionQueryEngine` (with abstract `searchSessions` and `searchEvents`) is a concrete `*SessionQueryEngine`. The search methods delegate to a `SearchBackend` interface supplied by the concrete provider. `Init()` installs the projections and `Provide()` registers `Key`.
- `dsh-tool-todo` is a type-only import in DSH, so `todo/write` data is decoded locally in `extraction.go` instead of importing a todo package.
- Titles use `sessiontitle.FoldSessionTitle` and `SessionTitleSnapshot` from `packages/session/session-title`.
- The optional `sessionPersistence` is looked up per call with `ctx.Get(persistence.Key)`, not through a `ctx.inject` child fiber. The binding identity is the interface value. `session-query-sqlite` ports the real child-fiber binding.
- `AbortSignal` maps to `context.Context`. An abort reason is `context.Cause`.
- There is no deep-freeze. Returned events and headers are detached copies made through `session.SnapshotSessionEvent`.
- Go maps are unordered, so ordered slices are used wherever DSH relies on `Map` insertion order.
- The observation cache keeps its LRU order in an explicit slice.
- A projection panic is recovered and reported as `SESSION_QUERY_CORRUPT_SESSION`.
- A nil top-level filter slice counts as empty. A nil `Values` inside a filter is the DSH "not an array" error.
- `localeCompare` uses `golang.org/x/text/collate` with `language.Und` (ICU root).
- Text filters compile to RE2 with a JS `\s` class. JS-only regex syntax such as lookaround is not supported.

## Tests

The Go tests port these specs:

- `search-helpers.spec.ts` and `list-metadata.spec.ts`: ported as
  `search_helpers_test.go` (all cases).
- `session-query.spec.ts` → `session_query_test.go`: exact reads, live
  preference, titles (live-preferred, batched, bounded concurrency,
  cancellation), event window, merge/conflict, persistence health,
  corruption/absence, direct config, filters and surface classification.
- `tracing.spec.ts` → `tracing_test.go`: lineage, deep descendants, event
  replacement/source links, engine trace.
- `observation.spec.ts` → `observation_test.go`: live leases and fixed cut,
  cold balance and revision cache, LRU eviction, cold failure mapping.

Backfilled spec cases:

- `session_query_cancellation_test.go`: exact pre-abort reasons, in-flight
  forwarding with cleanup ordering, and cancellation preserved after an
  ignoring backend, for `listSessions`/`filterSessions` and for
  `traceSession`/`traceEvent`/`readEvent` (list and persisted-inspection
  cancellation included).
- `observation_extra_test.go`: a live cut that stays fixed when the log grows
  before the first read with events shared across leases; the pinned
  prepared-cache sweeps (pinned entries past capacity, eviction continuing past
  pins to the bound, eviction on release, release sweep); a live Session
  attaching during the snapshot stat; source-conflict/failure/abort mapping for
  stat and read; live title results preserved across missing persistence, a
  listing failure, and a late attachment.
- `tracing_extra_test.go`: detached trace arrays and target records; target
  existence checked before surface or source-event analysis; `surfaceOp` on a
  non-surface event and invalid surface logs rejected as
  `SESSION_QUERY_INVALID_SURFACE`; the same surface contract on `listEvents`.

Backfilled seam and composition cases (`observation_seams_test.go`):

- **"retries the live path when the store rejects preparation for a live
  owner"** — **ported**. The store's preparation is a package-level
  `prepareRestored` seam; the test makes it create the racing owner and reject
  (exactly where DSH spies `ctx.sessions.prepare`), and the observation must
  come back from the live Session with one stored read.
- **"hydrates prepared projections through a mounted projection cache"** —
  **ported** as a real composition (`storage` + `storage-json` +
  `storage-domain` + `session-projection-cache` + this engine). DSH asserts the
  fake's call count; the Go cache is a concrete service, so the test asserts
  the mounted branch produces the hydrated snapshot (asOfSeq 0, live
  projection keys) and that the no-cache fallback agrees with it.
- **"folds and discards each completed log before its worker dequeues another
  inspection"** — **ported** over a gated read (`memoryPersistence.readGate`):
  four workers claim the first four logs, releasing the first lets the fifth
  inspection start, and every result stays ordered and fulfilled. The spec's
  lazy-getter timing guard has no Go counterpart (Go decodes eagerly and keeps
  no log after the fold), so the read ordering is the deterministic guard; the
  four workers also claim their slots in scheduler order, so only the set of
  started ids is asserted.
- **"drains started title inspections after cancellation without starting
  queued ids"** — **ported**: two blocked inspections are drained by
  cancellation, no queued id is ever read, and the batch rejects with the
  cancellation cause.

## 未移植（非宿主行为）

- Optional-persistence child-fiber quiescence on disposal ("awaits
  optional-persistence child-fiber quiescence on disposal"): this port resolves
  the optional persistence per call instead of binding a child fiber
  (deviation 4), so there is no child fiber whose cleanup could be awaited. The
  behaviour is covered where the binding lives, in `session-query-sqlite`:
  `TestDisposalAwaitsTheOptionalPersistenceQuiescence` unmounts the engine while
  a search holds the source and requires the disposal to wait for it; the
  cordis disposal ordering itself belongs to the kernel's own suite.
- Cancellation-cleanup timing cases whose only observable is JS promise
  ordering ("waits for persistence cleanup before rejecting" **is** covered;
  the remaining ones assert microtask interleavings that Go does not have).
- Type-level tests and TS-only invalid-input cases. Examples are
  `query: 1 as never`; these inputs cannot be expressed in Go.

## Deviation found and fixed

`SessionCorpus.Load` used to adopt each event with
`session.SnapshotSessionEvent`, whose surface-metadata validation rejected a
surface-invalid stored log *before* the analyses ran. That leaked an untyped
error and, worse, reported `SESSION_QUERY_INVALID_SURFACE` where DSH reports
`SESSION_QUERY_EVENT_NOT_FOUND` (the target-existence check precedes the fold).
`Load` now clones events like DSH's `structuredClone` (`cloneSessionEvent`) so
the folded analyses own the surface verdict; `traceEvent`, `listEvents`,
`readSurface` and document building now report the DSH code and message prefix.
The clone still validates the event envelope, event-data shape and message
shape (Go's event type requires them); only surface metadata is deferred.

## Byte-level evidence

`testdata/dsh/session-query-dsl.golden.json`, generated by
`tools/dshgolden/session-query-dsl.mjs` from the published
`@deepseek-ai/dsh-session-query` npm lib, is compared by `golden_test.go`. It
pins the semantic-document projection (surface classification and extracted
text), every metadata and literal-text filter case, the logical-session filter
cases, and the canonicalized (materialized) filter objects.
