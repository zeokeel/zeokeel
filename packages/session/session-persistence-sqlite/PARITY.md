status: done

# PARITY — packages/session/session-persistence-sqlite

DSH: `packages/session/session-persistence-sqlite` (`@deepseek-ai/dsh-session-persistence-sqlite` v0.2.3-alpha.3). Row registered (`@deepseek-ai/dsh-session-persistence-sqlite`); not in the base profile, as in DSH. Provides `sessionPersistence` (`sessionpersistence.Key`).

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `resources/sql/**` | `resources/sql/**` (verbatim, `//go:embed`) |
| `src/index.ts` | `index.go` (plugin `session-persistence-sqlite`, `Config{root, compression, listConcurrency, recovery, coldAfterDays}`, live routing through `session.OnEvent/OnFlush/OnDisposed`) |
| `src/persistence.ts` | `persistence.go` (`SqliteSessionPersistence`, routing records `<root>/.segments/<sha256(id)>.json`) |
| `src/migration.ts` | `migration.go` (`LegacySessionMigration`: serialized per-id JSONL import, 50 ms reader retry) |
| `src/sqlite.ts` | `sqlite.go` (`SqliteStore`, group commit), `handle.go` (`SqliteSessionHandle`), `cold_store.go` (archive half) |
| `src/buffer.ts` | `buffer.go` |
| `src/codec.ts` | `codec.go` |
| `src/row.ts` | `row.go` (codecs 0 JSON / 1 zstd / 255 set-aside, zstd from 1024 UTF-16 units) |
| `src/derive.ts`, `src/derivations.ts` | `derive.go`, `derivations.go` (`llm_calls`, `tool_calls`, `tool_results` + `session_tools`, `compactions`) |
| `src/migrations/{index,types,frames,cold}.ts` | `migrations.go` (1→2 frames, 2→3 cold) |
| `src/cold.ts` | `cold.go` (`.jsonl.zst` archives, codec 254) |
| `src/schema.ts`, `src/sql.ts` | `schema.go` (`SchemaVersion` 3, `ApplicationID` 0x44535043), `sql.go` |
| `src/vacuum.ts`, `src/worker.ts` | `vacuum.go` |
| `src/paths.ts`, `src/lease.ts`, `src/win32.ts` | reused from `session-persistence-jsonl` (`SessionDir`, `AcquireSessionWriteLease`, `PublishNewFileWin32` / `EnsureDurableDirectoryWin32`). DSH keeps identical copies of these files, so one verified implementation serves both. |
| — | `publish_unix.go` / `publish_windows.go`, `directory_unix.go` / `directory_windows.go` (platform halves of cold-archive and routing publication and of durable directory creation) |
| — | `db.go`, `errors.go` (Go-only helpers: the `DatabaseSync` surface and HarnessError codes) |
| `tests/persistence.spec.ts` | `contract_test.go` (shared `persistencetest` contract against the mounted plugin, with reopen; plugin and live-routing cases) |
| `tests/schema.spec.ts` (schema creation, v1 frame-layout conversion) | `migration_test.go` |
| `tests/group-commit.spec.ts` | `group_commit_test.go` (one commit per round across 16 writers, sequential checkpoints, 1024-event group cap without splitting a batch, noncontiguous batch rejected alone, savepoint-only rollback, whole-group rollback, savepoint-rollback failure aggregate, unknown COMMIT outcome poisons the store, publication pending/failing per batch) |
| — | `group_commit_deadline_test.go` (Go-only: `commitCoalesceMax` ends a coalesce wait a never-satisfied barrier would otherwise pin, and the queued group is committed once) |
| `tests/relationships.spec.ts` | `relationships_test.go` (inherited marker in an unseeded artifact, seeded header whose cut differs, unknown required event classified as unsupported with the database location) |
| `tests/open-lifecycle.spec.ts` | `open_lifecycle_test.go` (cancellation after lease acquisition and during the restore read release every lease) |
| `tests/routing.spec.ts` | `routing_test.go` (routing read failure validated, unreadable routing directory refused before listing, orphan record refused for stat and list, identity/corruption records, idempotent publication) |
| `tests/structure.spec.ts` | `structure_test.go` (whole-batch rollback and untouched metadata on a later insert failure, incompatible `user_version` refused with rows retained, long history across decode groups with midpoint slices) |
| `tests/recovery-regressions.spec.ts` | `recovery_test.go` (a lock reported as locked and never replaced, retryable append after an automatic rollback, unknown outcome retained when COMMIT ended the transaction, routing records moved with a damaged database) |
| `tests/legacy-open.two-process.e2e.ts` | `twoprocess_test.go` (real second OS processes, the re-exec'd test helper, with the pause/contention seams of `legacyImportSeams`: one database initialized while two processes first open different Sessions; a competing reader reports contention and then opens once the import commits, for a first opener holding read or write; a competing writer refused while the write lease is held; SIGKILL mid-import releases ownership and a retry completes the import; the legacy source stays byte-identical throughout) |
| `tests/storage-failures.spec.ts` (cases needing no injected statement failure) | `storage_failures_test.go` (listing refused when a stored header names another Session; live events for a Session without a writer ignored; the 256-event count threshold commits without the deadline and close drains the trailing batch; the fixed 200 ms deadline commits the batch and leaves no timer behind) |
| `tests/storage-failures.spec.ts` (group-commit/unknown-outcome cases) | already in `group_commit_test.go`, `recovery_test.go`, `routing_test.go` |
| `tests/listing.spec.ts` | `listing_test.go` (an identity materialized after the pending snapshot is listed once, corrupt and unsupported headers omitted and refused by stat, 201 Sessions listed through one metadata query with no payload reads) |
| `tests/write-deadline.spec.ts` | `write_deadline_test.go` (a threshold batch and its follow-up settle in order, a follow-up deadline commits no second append batch while the first group holds the connection, an immediate close keeps the settlement event). The case gate holds the first append group's `SAVEPOINT batch`, not the first `BEGIN`: a derived-table rebuild runs on its own goroutine and may commit an empty transaction meanwhile (Go-only; DSH's single event loop has no such goroutine), so only append batches are counted. |
| `tests/unknown-outcome.spec.ts` | `unknown_outcome_test.go` (every cached/primed/pending handle rejects with the one retained failure and its leases are released, a creation lease completing after the store went unknown is refused and released, a queued second Session never begins a transaction) |
| `tests/storage-failures.spec.ts` (fault-injection cases) | `storage_failures_close_test.go` (drain and release failures aggregate on close, a database close failure is reported after a clean drain, a failed `PRAGMA optimize` joins the disposal aggregate, failed writer barriers and disposal failures keep their cause) |
| `tests/cold.spec.ts` (core cases) | `cold_test.go` (one archive for an idle Session with codec-254 rows and a locator, restore on a fresh store's read, young Sessions skipped, a damaged archive refused with the locator and file preserved) |
| `tests/schema.spec.ts` (refusal, paths, summary) | `schema_extra_test.go` (four foreign-database refusals judged again on the next attempt with the database intact, a newer version and a missing table refused, Segment paths to each cut, immutable ancestry, reads through `session_events`, `session_summary` columns) |
| `tests/cold.spec.ts` (leap timeout, non-contention lease error, SQLITE_BUSY during warm, failing archive removal, held-reader fallbacks, touch errors, `.cold` set-aside recovery, concurrent warm) | `cold_races_test.go` (a lease held by another store yields `SESSION_STORAGE_LOCKED` after the production busy deadline; a non-contention lease error propagates instead of being retried; a held write lock maps the warm commit to `SESSION_STORAGE_LOCKED`; a refused unlink is reported through `ReportArchive`; a missing locator and a damaged archive stay corruption for a held reader; a refused touch fails the open while a busy one is reported; a damaged database moves its `.cold` directory to `.unreadable-<stamp>.cold`; two waiters share one restore. DSH injects `Date.now`/lease spies; Go holds a real lease or lock) |
| `tests/cold.spec.ts` (archive cap, short stream, publication failure, strict `readArchive`) | `cold_races_test.go` (a short stream and a 257 MiB stream are not archived and write no file, a refused publication leaves no staging file, and the incomplete/future-version/retired/envelope/unknown-required/unseeded archive refusals keep their error classes) |
| `tests/cold.spec.ts` (candidate scan failure, compaction write wait, disposal joining compaction) | `cold_races_test.go` (a dropped `cold_segments` reports the candidate query failure; a buffered live batch waits behind an accepted compaction and commits after it; disposal joins that compaction and refuses later requests) |
| `tests/schema.spec.ts` (v1 frame-layout boundaries: longer/shorter frame, stand-in time, dropped trigger, ancestry refusals, orphan frame, damaged events around readable ones, set-aside-only Session, set-aside log, no set-aside table, missing frame tables, rerun after a failed upgrade) | `schema_frames_test.go` (the four-Session `writeFrameLayout` fixture with per-row damage) |
| `tests/normal-fork-concurrency-validation.spec.ts` | `normal_fork_test.go` (closing-parent gating and cancellation, the nine cut/persisted pairs, the repaired prefix, grandchild and sibling cuts, a captured cut while ownership waits, a queued prefix, another store's unflushed prefix, read handles during writes with ownership transfer, one winner among overlapping creations, and a busy batch recovery) |
| `tests/write-recovery.spec.ts` (live events during a close drain, first-lease failure) | `write_recovery_test.go` (the closing drain holds its first batch while a live event arrives; a refused first lease is reported and the retained event is persisted by a later flush) |
| — | `perf_test.go` (append throughput, single read/stat, listing growth and single-read-versus-listing bounds), `golden_test.go` (DSH↔Go, see below) |
| `tests/cold.spec.ts` (idle period, held remote reader, eviction refusal, changed envelope, writer-held eviction, compaction keeping the archive, compaction under a write lock, compaction on an unopened store, candidate paging across batches, the default 30-day window with warning logs) | `cold_extra_test.go` |
| `tests/schema.spec.ts` (planner statistics after a write, "accepts its own database again", the current objects and columns, one step per version, ordered/skipped step application, the step notice, an unreadable version, missing tables at the current version, a wrapped step failure) | `schema_steps_test.go` |
| `tests/rows.spec.ts` | `rows_test.go` (row codec per value and at the 1024-unit threshold, envelope columns, contradictions and damaged values, column validation, one row per sequence, per-value codecs, SQL-visible columns, fork/import bases, sliced reads across the fork boundary, empty batches, append-only triggers, row corruption refusals, the plugin's default config and default-compression derived tables) |
| `tests/buffer.spec.ts` | `buffer_test.go` (first deadline kept, failed batch retained and retried, no replay after a commit with a publication failure, held events without scheduling, a rejected queue pausing automatic writes, joined drains and bounded follow-up batches). DSH drives fake timers; the Go cases use short real delays and join on the buffer's own state. |
| `tests/codec.spec.ts` | `codec_test.go` |
| `tests/sql.spec.ts`, `tests/paths.spec.ts` | `sql_paths_test.go` (embedded files are exactly resources/sql, kebab-case by folder, one read per instance, a missing file names itself, path escaping and project keys) |
| `tests/legacy-import.spec.ts` | `legacy_import_test.go` (the released migration first, a torn tail's readable prefix, seeded inheritance into one root Segment for both compressions, continuation after reopen, one import for concurrent readers, reads while a writer owns, waiting for the active JSONL writer, a cancelled waiting reader) |
| `tests/publication.spec.ts` | `publication_test.go` (a committed Session served without its routing record and repaired by the next commit, a live routing failure reported once and retained, an empty committed Session reopened, the committed import used when routing fails). The cases inject a failing routing publisher instead of mocking `node:fs/promises`. |
| `tests/structure.spec.ts` (cut inside an earlier ancestor, bounded fork prefixes, a 128-deep descendant chain) | `structure_extra_test.go` |
| `tests/write-recovery.spec.ts` (pre-cancelled flush) | `write_recovery_test.go` |
| `tests/derive.spec.ts` (built-in derivations, identifier gate, extra table and version bump) | `derive_spec_test.go` (model calls from a metered assistant message and a compaction summary, and no row without usage or route; tool calls; tool results with call/error flag/code and no call for a replacement result; prune and summary compactions; the snake-case identifier gate for names, columns, indexes and views; an extra derivation's table/indexes/views and a version bump refilled from stored events). The store-level rebuild/cursor/failure choreography is still compared table-by-row in `golden_test.go` and `relationships_test.go`. |
| `tests/structure.spec.ts` (read-count assertions) | `structure_reads_test.go` (a 16-deep fork chain reads zero stored event rows while resolving Segment ancestry; a warmed sliced read costs one Segment query and a cold read two — Go loads the chain on the first read, where DSH primes it during `open`) |

## DSH goldens

`tools/dshgolden/session-persistence-sqlite.mjs` uses only the published npm libs. It replays `testdata/golden/scenario.json` (headers with every optional member, a 3000-character zstd row, tool, LLM and compaction events) through the DSH plugin into `testdata/golden/{none,zstd}`. It also imports the JSONL golden root of session-persistence-jsonl into `testdata/golden/import`. Each root comes with a `dump.json` holding the schema SQL, pragmas and every table row.
- DSH → Go: Go opens all three DSH databases, lists them and reads every Session identically. Each DSH routing record matches Go's encoding byte for byte before the test points it at the copied database.
- Layout: Go writing the same scenario (and importing the same JSONL root) gives identical `sqlite_master` SQL, `user_version`, `application_id` and `journal_mode`. Every row of every table matches, derived tables included. Only the random segment UUIDs differ, and zstd payloads are compared decompressed.
- Go → DSH: the DSH plugin (`verify` mode) lists and reads Go-written roots of both compressions (the test skips without node).

## Deviations

1. zstd payload bytes come from klauspost/compress (level 3, CRC on; archives at level 12), not Node's libzstd. The frames are standard and both sides decode both. Only the compressed bytes differ.
2. Compaction (`CompactStorage`, VACUUM plus WAL truncate) runs on a separate connection in-process, not in a `worker_threads` worker.
3. Group commit matches DSH's shape (one transaction per group, a savepoint
   per batch, the 1024-event cap). DSH yields once to its event loop before
   taking a group; Go has no single event loop, so the drain waits until no
   append is still encoding and a poll (`commitCoalescePoll`, 500 µs) observed
   no new arrival. Grouping tests pin the round with a Go-only barrier seam
   (`appendGroupBarrier`).

   That wait needs a bound DSH does not have, so `commitCoalesceMax` (2 s) is a
   Go-only mechanism, not a ported constant: DSH's equivalent wait is one
   event-loop turn, which has no duration to match, and `COMMIT_GROUP_MAX_EVENTS`
   (1024) bounds a group's size, not its admission wait. 2 s is chosen as an
   upper bound — orders of magnitude above the handful of polls a healthy round
   needs, so it never splits a round that is still arriving, and finite so a
   round that can never complete cannot pin the drain and every append behind
   it forever. On expiry the coalesce gives up and commits the group already
   queued: the deadline reduces grouping, it never drops a batch.
   `group_commit_deadline_test.go` pins that contract. Case deadlines in this
   package are `groupCommitCaseTimeout` (10 s), deliberately an order of
   magnitude above `commitCoalesceMax`, so a case never abandons (and later
   re-reads) a batch the coalesce wait is still about to commit.
4. Concurrent cold-Session restores share one result. DSH also reference-counts aborts, so a cancelled waiter does not cancel the shared restore.
5. On Windows, routing-record and archive publication and durable directory
   creation now go through the JSONL backend's `PublishNewFileWin32` /
   `EnsureDurableDirectoryWin32` (one MoveFileExW write-through move, no
   check-then-rename and no non-durable MkdirAll), the same primitive DSH's
   identical win32.ts copy uses. That implementation is verified on every host
   by `session-persistence-jsonl`'s `win32_test.go` and compiled for Windows by
   cross-vet.
6. `setExecSeams` (db.go) is a Go-only test seam standing in for vitest exec
   spies. It holds the before/after pair behind a lock and serializes a hooked
   statement with its own callbacks: a store's derived-table rebuild executes
   statements on its own goroutine, so plain package variables raced with them
   under `-race`, and the unknown-outcome cases need one statement's hooks and
   the statement itself to stay together.
   `legacyImportSeams` (`migration.go`) is the Go peer of the method spies
   `legacy-open.two-process.e2e.ts` installs on the JSONL reader's `prepare` and
   the store's `acquireSessionLease`, letting a re-exec'd child process pause
   inside an import. Both are nil in production.
7. `setDirectorySyncSeam` (directory_unix.go), `setQuerySeam` (db.go) and
   `setRoutingReadSeam` (persistence.go) are Go-only test seams standing in for
   the vitest `node:fs/promises` and `DatabaseSync.prototype.prepare` spies of
   `directory-durability.spec.ts`, `structure.spec.ts` and
   `list-concurrency.spec.ts`: they wrap one directory synchronization (and can
   refuse it), report each read with its row count, and report each routing
   record read. All are nil in production.
8. `setAppendWriteSeam` (sqlite.go) holds one append batch (the Go peer of the
   `SqliteStore.append` spy in `normal-fork-concurrency-validation.spec.ts`),
   `setCompactionSeam` holds one accepted compaction, and
   `setArchiveRemoveSeam` (cold_store.go) refuses one archive unlink (the peers
   of `vacuumStorage` and `node:fs/promises.rm` spies). All are nil in
   production.
9. A read open that joined a closing writer now reports that writer's batch
   failure instead of reading the rows the failed batch never wrote, and fork
   creation waits for the closing parent under its own context because DSH's
   `create()` is abortable while the parent drains (`normal-fork` cases). Both
   were repaired minimally while porting those specs.
10. `setScanExistsSeam` (sqlite.go) replaces the store's own existence probe for
   one Scan, `setPreparedSpy` (db.go) observes prepared-statement texts,
   `setCloseSeam` replaces the connection close, and `setLeaseReleaseSeam`
   wraps one handle's lease release. They are the Go peers of the vitest
   instance/prototype spies `listing.spec.ts`, `storage-failures.spec.ts` and
   `cold.spec.ts` install (`SqliteStore.prototype.exists`,
   `DatabaseSync.prototype.prepare`, `...prototype.close`,
   `SessionWriteLease.prototype.release`) and are all nil in production.

## 未移植用例（非宿主行为 / 环境与测试机制，逐条）

DSH spec 的**宿主行为全部移植**，A 类余量已清零；下表是仍未逐条翻译的**用例**与真实原因。
新补的用例文件见上表（`cold_races_test.go`、`schema_frames_test.go`、`normal_fork_test.go`、`write_recovery_test.go`）。

| DSH spec | 类别 | 原因 |
| --- | --- | --- |
| `tests/cold.spec.ts` 中仅在 store 内部同一快照里伪造句柄/改行的用例（"skips in-store active handles…" 的第三段、归档中 disposal 等待、写打开在 lease 前后被别人追加的 primed 长度错配） | 测试机制（B） | 需要在 `ensureWarm` 与 `admit` 之间、或候选快照与驱逐之间暂停，Go 的分支本身由真实并发与 `cold_races_test.go` 的 warming 竞争、writer-held、envelope-changed 用例覆盖；宿主行为无缺口。 |
| `tests/cold.spec.ts` 的 `touch` 竞争与 `setAside(.cold)` 的 `.cold` 内 disposal 等待交错 | 测试机制（B） | 断言的最终状态（touch 被报告/拒绝、`.cold` 目录被移到 `.unreadable-<stamp>.cold`）已由 `cold_races_test.go` 覆盖，缺少的只是 DSH 用 `Date.now`/方法 spy 制造的中间态。 |
| `tests/event-rows.e2e.ts` | 非宿主行为（C） | 用 DSH 的 loader-smoke 跑真实 headless profile。Go 侧同一装配由 `apps/cli` 的集成测试与 `golden_test.go` 的派生表逐行比对覆盖；DSH smoke 依赖 DSH 的 loader 与 mock CLI，不在本包。 |
| `tests/rows.spec.ts` 的 "decodes a long history in groups and yields between them" | 不可表达（C） | 断言读取期间的 `setImmediate` 让步次数；Go 没有单事件循环（`structure_test.go` 的 600 事件跨组读取覆盖同一数据路径）。 |
| `tests/win32.spec.ts` 的原生 Windows 执行 | 环境（D24） | 与 jsonl 包共用同一实现；算法与 errno 词汇由 `session-persistence-jsonl/win32_test.go` 在每台主机上验证，原生执行留在交叉编译/交叉 vet 通道。 |

`recovery-regressions.spec.ts` and `legacy-open.two-process.e2e.ts` have their
Go peers (`recovery_test.go`, `twoprocess_test.go`). `lease.spec.ts` behaviour is
covered by `session-persistence-jsonl`'s `lease_test.go` through the same lease
code.
