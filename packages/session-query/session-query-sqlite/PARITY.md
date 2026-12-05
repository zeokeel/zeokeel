status: done

# PARITY — packages/session-query/session-query-sqlite

DSH: `packages/session-query/session-query-sqlite` (`@deepseek-ai/dsh-session-query-sqlite`). A row is registered as `@deepseek-ai/dsh-session-query-sqlite`.

- It injects `sessions` and `sessionProjections`. `sessionPersistence` is optional and bound through a `ctx.Inject` child fiber, as in DSH.
- It provides `sessionQuery` (`sessionquery.Key`, value `*SqliteSessionQueryEngine.SessionQueryEngine`).
- SQLite runs on `modernc.org/sqlite`, following `session-persistence-sqlite`.
- No Remote methods exist (`typert.remote-client.js` has none).

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` (`SqliteSessionQueryEngine`, `Plugin`, `ConfigSchema`, reconciliation, queries, cursors) |
| `src/query.ts` | `query.go` |
| `src/schema.ts` | `schema.go` (`SessionQuerySqliteSchemaVersion` 8, application id `0x44534851`; persistent and TEMP DDL copied verbatim) |
| — | `db.go` (Go-only `DatabaseSync` surface over one `*sql.Conn`) |

The config schema matches DSH:

- `path`: required.
- `openAt`: `startup` | `first-search` | `never`, default `startup`.
- `journalMode`: `wal` | `delete` | `truncate` | `persist`, default `wal`.
- `defaultLimit`: default 20. `maxLimit`: default 100. Both are limited to 1..`SqliteMaxPageLimit`.
- `snippetChars`: default 240.
- `readWindowMax`: default 50.
- `persistedReadConcurrency`: default 4.
- `preparedSessionCacheSize`: default 5.

`SessionQuerySqlitePathKey` (`launcherSessionQueryPath`) is exported as a constant only, which is
everything DSH's own build does with it (2026-12-03): the published
`lib/index.js` declares `const SESSION_QUERY_SQLITE_PATH_KEY = "launcherSessionQueryPath"` plus the
`Context` member `launcherSessionQueryPath?: string`, and **no code reads or writes either** — not in
`src/`, not in the published `lib/`, not in any launcher (`apps/cli`, `packages/sdk/*`). It is a
declared-but-unfilled boot-context slot, and DSH's own Cordis catalog records it as "not a service:
launcher-provided boot-context value" (`scripts/gen-cordis-catalog.ts`). The config `path` is the only
source of the index path in both builds, so there is no launcher behavior to port and the Go side keeps
the name as a constant for callers that want the DSH spelling.

## Deviations

- The DSH subclass becomes composition: `SqliteSessionQueryEngine` embeds `*sessionquery.SessionQueryEngine` and implements `SearchBackend`.
- The promise-tail serializer becomes a 1-slot channel gate. A cancelled wait leaves the queue.
- Readiness is a shared once-opened `done` channel.
- `close()` is idempotent and waits for the gate and readiness before closing the connection.
- The DSH binding `Symbol()` becomes a pointer to a non-zero-sized struct.
- `AbortSignal` maps to `context.Context`. An aborted wait reports `SESSION_QUERY_ABORTED` and does not preserve the exact JS abort reason.
- Cursor and fingerprint JSON use ordered objects so the bytes match `JSON.stringify`.
- `localeCompare` uses `x/text/collate` with `language.Und`.

## Deviations (continued)

- A plugin-mount failure loses the typed `SessionQueryError` code: the kernel
  re-wraps every `Activate` error as `plugin failed: <message>` without a cause
  (`app-boot` documents the same kernel behavior). Index-open failures therefore
  assert on the DSH message text at mount time; the code is still asserted on the
  direct constructor and on `search`-time failures.

## Tests

`query_test.go` ports `tests/query.spec.ts` in full, except the non-text inputs that cannot be expressed in Go.

`sqlite_test.go` ports these cases from `tests/sqlite.spec.ts`:

- config defaults and validation;
- first-search mode, which does not open the database at mount or disposal;
- `never` mode, where search is disabled but reads and traces still work;
- Unicode61 two-character tokens;
- literal phrase tokens, stable ties and bounded snippets;
- live and persisted ranking;
- diacritic snippets;
- cursor binding, staleness and invalidity;
- stale cursors after a persistence topology change;
- invalid requests;
- the FTS5 predicate boundary and the portable binding limit;
- persistence mount, shadow, reveal and unmount;
- no persisted read while a session is live;
- reconciliation of new, changed and deleted sessions with revision reuse;
- churn that still fails after one retry;
- malformed and typed persistence failures;
- header conflicts;
- reopen dropping the live overlay while keeping the persistent base;
- owner-only database and WAL file creation;
- refusal of foreign tables at startup and in deferred first-search;
- pre-abort and close behaviour;
- concurrent first searches.

Backfilled spec cases:

- `sqlite_index_test.go`: assistant reasoning excluded while visible answer text
  is indexed; all surfaces by default with metadata applied before ranking;
  the 125,000-value filter list and the aggregate portable-binding ceiling;
  queued request/filter value ownership before the serializer.
- `sqlite_reconcile_test.go`: external-writer replacement refresh; recovery after
  source and SQLite transaction failures; live owner attaching during
  observation; a live owner attaching during a persisted read (observation-only,
  stored log unchanged); one live owner replacing another; a stale list
  rejection discarded after unmount; retry against a replacement binding;
  reload of a replacement source with colliding opaque revisions; a source
  unmounting during listing; snapshot population changing mid-observation.
- `sqlite_schema_test.go`: owner-only persistent rollback journal; an existing
  database file's mode preserved; filesystem failure while pre-creating;
  recognized incompatible schema reset; refusal of unknown/foreign tables
  without mutation (application id, augmented index, canonical table,
  `sqliteX`); deferred invalid-database failure only in first-search mode; no
  partial service after an open failure.
- `sqlite_cancellation_test.go`: one reconciliation signal forwarded through
  both snapshot lists and the persisted inspection (sessions and events); no
  observation for a pre-aborted search; cooperative list cancellation awaited
  before rejecting; a second search kept serialized while an abort-ignoring
  list finishes; an abort-ignoring inspection awaited without starting another
  or the after-list; queued and future work rejected while close waits for an
  accepted search.
- `sqlite_integration_test.go`: the real JSONL backend combined with the real
  search service (same key, keyless); unchanged persisted generations preserved
  while reconciling (SQLite row generations inspected directly); a reopened
  derived index skipping unchanged revisions and reloading another store.

Backfilled seam cases (`sqlite_seams_test.go`):

- "uses the reconciled persistence binding through the query boundary" —
  **ported**. The `afterReconcile` seam unmounts the source at exactly the
  boundary DSH spies; the search still answers from the captured binding, and
  the following search reports `SESSION_QUERY_SESSION_NOT_FOUND`.
- "retries if the persistence binding changes while live sessions are
  observed" — **ported**: the test replaces the binding identity from the
  source's list hook (DSH spies `ctx.sessions.list`), and the attempt is
  discarded and re-observed, reading the stored log twice.
- "awaits optional-persistence child-fiber quiescence on disposal" —
  **ported as the analogous observable**: this provider is where the optional
  persistence binding lives, and
  `TestDisposalAwaitsTheOptionalPersistenceQuiescence` unmounts it while a
  search holds the source, requiring the disposal to wait for that search to
  settle instead of dropping it.
- "checks cancellation after readiness before reconciliation accesses SQLite" —
  **ported** at the deterministic Go boundary: cancelling right after
  reconciliation rejects with `SESSION_QUERY_ABORTED` before any SQL runs
  (reconciliation's own observation read has happened, as in DSH). DSH also
  asserts the microtask window inside its `_ensureReady` spy; Go's readiness is
  a channel handshake with an abort check at every step, so that window does
  not exist.

## 未移植（非宿主行为 / 环境类）

- `_open` spy cases (open-once and the shared readiness promise): Go has no spy
  seam; concurrency is covered by `TestConcurrentSearchesSerialize`.
- "normalizes a rejected readiness wait": Go's readiness handshake is a
  channel, not a promise, so there is no ordering window to assert; pre-abort
  and close cover the observable outcomes.
- "fails plugin initialization without an unhandled rejection": unhandled
  rejections do not exist in Go; `TestNoPersistedServiceIsLeftAfterOpenFailure`
  asserts the partial-service part.
- File-mode cases for non-Linux platforms: this repository is Linux-only; the
  Linux assertions (owner-only database/WAL/rollback journal, preserved modes)
  run in `sqlite_schema_test.go`, and Windows has its own publishing tests in
  `session-persistence-sqlite`.
- Real JSONL persistence `tests/load-path.e2e.ts` (launcher e2e, not ported).

DSH `tool-session-list` (the consumer of this service) is ported as its own
package, `packages/session-query/tool-session-list`.
