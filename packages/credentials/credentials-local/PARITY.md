status: done

# PARITY — packages/credentials/credentials-local

DSH: `packages/credentials/credentials-local` (`@deepseek-ai/dsh-credentials-local` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| — (`@deepseek-ai/dsh-atomic-write`) | `atomic_write.go` |
| — (`yaml` 2.9.1 `Document` / `stringify`) | `yaml_edit.go`; parser/stringifier port shared in `internal/eemeliyaml` (`parse.go`, `stringify.go`, also used by boot/config-editor) |
| `tests/local.spec.ts` | `local_test.go` |
| `tests/records.spec.ts` | `records_test.go` |
| `tests/migration.spec.ts` | `migration_test.go` |
| `tests/review-fixes.spec.ts` | `review_fixes_test.go` |
| `tests/drain.spec.ts`, `tests/watcher.spec.ts` | `drain_watcher_test.go` |
| (shared helpers) | `fixtures_test.go` |

## Deviations

1. **Text-surgical YAML editor instead of eemeli `Document`.** Writes patch only the touched
   entry and render it with a port of eemeli 2.9.1's stringifier (plain/quoted/block choice,
   core-schema quoting, JSON escapes, 80-column flow folding, block chomping/indent indicators,
   `{}` for an emptied section, number formatting). Output is byte-identical to DSH for every
   document DSH itself writes and for the spec fixtures. Hand formatting eemeli would normalize
   elsewhere in the file (odd indents, spacing) is preserved instead of re-rendered.
2. A flow-style section or root that is edited is re-rendered through the model; comments inside
   that flow collection are dropped.
3. Parsing uses `gopkg.in/yaml.v3` plus a core-schema re-resolution; eemeli error codes are mapped
   best-effort (`DUPLICATE_KEY` and `MULTIPLE_DOCS` are exact; other codes report column 1 because
   yaml.v3 gives no column). `%YAML 1.2` is accepted. CRLF documents are not specially handled.
4. Integers are stored exactly (`*big.Int` / `int64`) rather than as JS doubles; plain Go maps in a
   payload are written with sorted keys (use `credentials.OrderedObject` to keep an order).
5. **Watcher.** chokidar is replaced by a stat-polling watcher at `max(debounceMs, 10)` ms; a change
   is refreshed once settled, and the first settled tick reconciles (chokidar's `ready`).
6. **Launch environment.** Resolved through `packages/util/launch-environment`
   (`LaunchEnvironmentOf` / `LaunchEnvironmentKey`), exactly as DSH: the launcher's snapshot when
   provided, else the inherited environment snapshotted at each call.
7. **atomic-write** comes from `packages/util/atomic-write`; `atomic_write.go` only keeps the
   positional-argument wrappers the call sites use.
8. No `AbortSignal` option; provider methods are synchronous (see `credentials` PARITY 1).
   Listeners and `ModifyRecord` mutators must not call write methods synchronously (the operation
   queue is serialized).
9. `Config.Watch` / `Config.DebounceMs` are pointers to tell "unset" from `false` / `0`.
