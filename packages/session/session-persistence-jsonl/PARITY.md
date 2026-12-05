status: done

# PARITY — packages/session/session-persistence-jsonl

DSH: `packages/session/session-persistence-jsonl` (`@deepseek-ai/dsh-session-persistence-jsonl` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` (registry row `@deepseek-ai/dsh-session-persistence-jsonl`) |
| `src/index.ts` | `index.go` (backend) + `plugin.go` (`name`, `Config`, `apply`) |
| `src/format.ts` | `format.go` |
| `src/storage.ts` | `storage.go` |
| `src/lease.ts` | `lease.go`, `lease_unix.go`, `lease_windows.go` |
| `src/win32.ts` | `win32_durable.go` (platform-independent vocabulary, semaphore name and durable-namespace algorithm) + `win32_windows.go` (MoveFileExW/staging binding); POSIX peers in `publish_unix.go` |
| `src/zstd.ts`, `src/zstd-private-decoder.ts`, `src/zstd-public-decoder.ts` | `zstd.go` |
| `src/generation.ts` | `generation.go` (+ `identity_*.go`, bigint stat identity) |
| `src/catalog-migration.ts` | `catalog_migration.go` |
| `src/migration-verifier.ts`, `src/worker.ts` | `generation.go` `VerifyJsonlCurrentGeneration` (bounded to 2 concurrent, in-process) |
| `src/testing/generation.ts` | `generation_seams.go` (the runtime's Go peer: an injectable GenerationFileSystem — open/write/close/readFile/readdir/stat/lstat/remove/link — plus `platform`, the Windows no-overwrite move and the single-operation seams) |
| `tests/jsonl.spec.ts` (contract wiring) | `contract_test.go` (shared contract, both compressions) |
| `tests/zstd.spec.ts`, `jsonl.spec.ts`, `generation.spec.ts` | `jsonl_test.go` (selected cases) |
| `tests/lease.spec.ts` | `lease_test.go` (all POSIX cases: contention, lock residue, inode verification and retries, injected open/flock/stat refusals, release and drain failures, idempotent release); Windows legalised by `win32_test.go` and the shared semaphore |
| `tests/win32.spec.ts` | `win32_test.go` (errno vocabulary incl. ENOTDIR/EBUSY/EXDEV/EINVAL, semaphore name case folding, durable-directory algorithm: missing ancestors, race tolerance, 255-byte staging component, publication refusal, non-directory component) |
| `tests/v3-restart-migration.spec.ts` | `migration_test.go` (read-only prepare, verified V4 publication, V3 identity unchanged, no repeated repair, unsettled restart refused) |
| `tests/migration-refusal.spec.ts` | `migration_refusal_test.go` (V3 watermark claiming V4, unknown required V3 type, own deferLoading tool definition, nested tool-result, V5 watermark retained, native orphan tool result as corruption) |
| `tests/segment-fork-source.spec.ts` | `fork_test.go` (fork copied from supplied history, competing creation, cancelled create, creation+cleanup failure aggregate) |
| `tests/lease.two-process.e2e.ts` | `twoprocess_test.go` (a real second OS process — the re-exec'd test helper — creates the Session and holds the kernel lock: exclusion while it lives, reads unaffected across processes, immediate takeover after SIGKILL; both compressions). `TestDSHIsExcludedWhileGoHoldsTheLease` is the reverse of DSH's own interop check: Go holds the lease and the published DSH package must refuse its write open, read fine, and append at the tail once Go releases |
| `tests/current-event-admission.spec.ts` | `admission_test.go` (unknown required metadata at EOF refused by both accesses with the generation's bytes and inode intact; ignorable `tool/code-dispatch*` retained through scanning and a provider append) |
| `tests/retired-content-admission.spec.ts` | `admission_test.go` (a released tool-result wrapper refused for V3 as unsupported and V4 — with and without a corrupt prefix — as corruption, the only generation preserved; an unknown ignorable payload keeps its opaque identity, V3 renamed to `plugin:future/opaque`) |
| `tests/generation.spec.ts` (publication failures) | `generation_faults_test.go` (eight cases: stage-sync failure removes the stage, colliding stage name never overwritten, non-collision publication failure cleans the stage, publication retained when the directory sync fails, committed generation retained when the post-publication stat fails, crash-style stage inert, identical racing target accepted, different racing target refused as target conflict) |
| `tests/catalog-migration.perf.ts` | `perf_test.go` `TestPerfBaselineCorpusScaling` (DSH's threshold-free corpus measurements turned into growth assertions: stat/read of one Session against a 200-artifact v3 corpus may not exceed 8× the empty-corpus baseline and must stay within 6× a header-only listing of the whole corpus) |
| `tests/generation.spec.ts` (remaining publication cases) | `generation_overrides_test.go` (streamed stage write+close aggregation, noncanonical case-insensitive collision, vanished ENOENT winner, the "never reopens the published target" readFile spy, the three Windows publication cases, a source change between prepare and publish, and stage cleanup aggregation) |
| `tests/content-admission.spec.ts` | `content_admission_test.go` (eleven carriers × both compressions × both accesses refused whole with DSH's exact message; admitted content read, published and reopened) |
| `tests/native-source-admission.spec.ts` | `admission_native_test.go` (producer-owned source kind refused with and without `ignorable`, external attribution and unknown ignorable payloads retained) |
| `tests/native-developer-admission.spec.ts` | `admission_native_test.go` (empty developer nodes, name-only additions, invalid header bindings, malformed ignorable data after a corrupt row, out-of-place replacements) |
| `tests/system-rebuild-admission.spec.ts` | `admission_native_test.go` (deferred system replacements reopen, every interrupted prefix accepted, a replacement outside its step refused) |
| `tests/v2-ptc-migration.spec.ts` | `migration_v2_test.go` (V2 bytes and inode retained, PTC rename, tool/image/title message identity, replay state, provider-neutral reopen) |
| `tests/v2-system-migration.spec.ts` | `migration_v2_test.go` (prompt chain and clear, read-only preparation, V2 retained through publication, local references remapped, pre-step surface refused without a V1 fallback) |
| — | `perf_test.go` append/read/list baselines, `golden_test.go`, `lease_interop_test.go` (DSH goldens, see below) |

## DSH goldens

`tools/dshgolden/session-persistence-jsonl.mjs` (published npm libs only) wrote
`testdata/golden/{none,zstd}` from `testdata/golden/scenario.json`, and a v0
fixture migration into `testdata/golden/migration-{input,none}`.
- Go reads the DSH roots (both compressions) and continues a DSH log.
- Go writes the same scenario: `none` is byte-identical file by file; `zstd`
  has identical layout, frame count and per-frame plaintext.
- Go's published v4 generation of the v0 fixture is byte-identical to DSH's.
- Manual cross-checks (env-gated tests): DSH `verify` mode reads Go-written
  roots of both compressions; with DSH `hold` mode holding `session.lock`, a Go
  write open fails with `SessionAlreadyOwnedError`.

## 未移植用例（非宿主行为 / 环境与测试机制，逐条）

DSH spec 的**宿主行为全部移植**；下表是仍未逐条翻译的**用例**与原因。新补的用例文件见上表
（`multi_edge_publication_test.go`、`fork_delivery_test.go`、`catalog_migration_test.go`，以及
`fork_test.go` 的 closing-parent 用例和 `session-persistence-sqlite/fork_shared_root_test.go`）。

| DSH spec | 类别 | 原因 |
| --- | --- | --- |
| `tests/teardown-loader.e2e.ts` | 按设计不做（D4） | 该 e2e 用 DSH 的异步模块 Loader 卸载整个宿主再看 teardown 顺序；Go 侧没有异步 ESM Loader（产品决定：插件编译期链接），`apps/cli` 的进程 teardown 另有集成测试。 |
| `tests/built-migration-worker.e2e.ts` | 按设计不做（D4/D22） | 打包后的 `worker_threads` 迁移 worker bundle；Go 无 worker bundle（迁移在进程内同步跑，PARITY 偏差 9 已记内存形态差异）。 |
| `tests/generation.spec.ts` 中只因 DSH 注入格式适配器而存在的用例（`encodeEvent` 抛错、非 Error rejection） | 不可表达 | Go 的 catalog 固定、错误永远是 error；没有宿主行为可观察（本就属"格式适配器注入"的测试机制）。 |
| `tests/win32.spec.ts` 的原生 Windows 执行 | 环境（D24） | 算法与 errno 词汇已移植并在每台主机上跑（`win32_test.go`）；原生执行留在交叉编译/交叉 vet 通道。 |
| `tests/load-path.spec.ts`、`tests/migration-verifier.spec.ts`、`migration-verifier-real.spec.ts`、`zstd.compat.spec.ts` | 覆盖在别处 | 加载路径/校验器/解压兼容性的同一行为由 `jsonl_test.go`、`golden_test.go`、`lease_interop_test.go` 与 `generation.go` 的校验路径固定；`zstd.compat` 的 Node↔Go 双向解码在 golden 测试里。 |

## Deviations

1. zstd frames are written by klauspost/compress (level SpeedDefault, CRC on,
   one frame per write, like Node `zstdCompress` with `ZSTD_c_checksumFlag`).
   Compressed bytes differ from libzstd; plaintext and framing are identical,
   and each side reads the other's files.
2. Torn final frames: klauspost yields nothing for an unterminated frame, so
   `DecompressZstdPrefix` re-frames the complete blocks (no content size or
   checksum, last-block bit on the final complete block) to recover the same
   plaintext Node's `ZSTD_e_flush` decode yields.
3. Windows lease: DSH does not lock the file on Windows; it takes the named
   semaphore `Local\dsh-session-lock-<sha256(lower(resolve(path)))>`. The Go
   port uses the same semaphore (not `LockFileEx`) so the two exclude each other.
   POSIX uses `flock(LOCK_EX|LOCK_NB)` on `session.lock` with DSH's inode recheck.
4. Windows revision identity uses size/mtime/creation time (no dev/ino without a
   handle); revisions are opaque tokens, so only change detection matters.
5. DSH's promise chain is a per-handle mutex; the migration preparation share is
   per (id, source revision) without the abort-on-last-waiter cancellation.
6. Cancellation is `context.Context`; DSH's 500 ms cooperative yield during
   long decodes is unnecessary in Go.
7. `Prepare` (legacy import) returns a commit function instead of an object.
8. Every `session/flush` reaches the backend's `OnFlush` participant (see
   core/session deviation 5).
9. The migration stage is encoded in memory and written in one call, where DSH
   streams chunks through a compressor pipeline to avoid a whole-artifact byte
   buffer. The bytes are identical; only the memory profile differs. A failed
   write and a failed close are still aggregated into one `AggregateError`, as
   in DSH.
10. `lease_test.go` and `fork_test.go` inject filesystem/flock/persist
   refusals through package-level seams (`leaseRefusals`, `persistBatchRefusal`)
   standing in for lease.spec.ts's vitest module mocks; they are nil in
   production. `generation_faults_test.go` and `generation_overrides_test.go`
   use `generationSeams`, the Go peer of `createJsonlGenerationTestRuntime`'s
   overrides: a partial filesystem (open/write/close/readFile/readdir/lstat/
   stat/remove/link), the platform switch and the Windows no-overwrite move.
   Each case installs only the operations it overrides and leaves the rest on
   the real filesystem. Each two-process test re-executes
   the test binary as the second OS process rather than spawning Node. `win32_test.go` runs the durable-namespace algorithm over an
   ordinary-filesystem publication stand-in, which is what DSH's mocked
   kernel32 binding does on every host.

## Concurrency notes (Go-only)

DSH's live batch timer runs on a single-threaded event loop, so its callback may
clear `batchTimer` unconditionally. Here `drainLive` can stop a timer and
`enqueueLive` can arm a new one before the expired callback runs, so the callback
would clear a timer it does not own and the handle would accumulate duplicate
timers (AUDIT-2026-12-03 #8). Each arming therefore bumps a generation and the
callback passes only that value: `clearBatchTimerFor(generation)` clears the
field only while the armed generation is still its own (a captured timer pointer
would itself race with the arming frame). Covered by `batch_timer_test.go`
(`TestBatchTimerCallbackKeepsNewerTimer`,
`TestBatchTimerCallbackClearsOwnTimer`, `TestLiveBatchTimerSurvivesRepeatedArming`,
run under `-race`).
