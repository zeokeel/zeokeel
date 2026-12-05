status: done

# PARITY — packages/workspace/workspace

DSH: `packages/workspace/workspace` (`@deepseek-ai/dsh-workspace` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-workspace` (web-app bundle, id `workspace`). Service `workspaceRegistry` (`Key`),
injects `storageDomain`, `sessionPersistence`; reads the optional `sessions` store.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`WorkspaceRegistry`, errors, events, `Plugin`, `Start`) |
| `src/entity.ts` | `entity.go` |
| `src/spec.ts` | `spec.go` (`WorkspaceRecord`, `WorkspaceDomainState`, `WorkspaceDomainSpec`) |
| `src/paths.ts` | `paths.go` (+ Node `path` / `fs` error helpers) |
| `src/types.ts` | `types.go` (`WorkspaceID`, `Workspace`, `SessionActivity`, `CodeNotFound`, `ResourceKind`) |
| `tests/workspace.spec.ts` | `workspace_test.go`, `harness_test.go` (bootstrap, create/lookup, delete, ordering, session ordering and validation, missing-dir membership, archive/pin, first-use preparation, pending-mutation recovery, paths) + `alignment_test.go` (bootstrap over a symlink alias with missing/non-directory/cwd-less headers, the missing-directory membership exemption and its reindex, first-use concurrency); see Test coverage notes for the two spec areas left as untested |
| — | `format_test.go` + `testdata/dsh/*.json` (DSH→Go read, Go→DSH bytes) |

## Disk format

The domain is `workspace` v2 (single JSON unit `<root>/workspace.json`). Records are written in
zod schema order. The global keeps JavaScript own-key order: DSH builds it with object spreads, so
keys added by a spread (`pendingMutation`, `defaultWorkspaceId`) land after the existing ones and a
spread that sets a key to `undefined` keeps its slot. `WorkspaceDomainState` tracks that order
(`with(...)`) and a parsed state takes zod's schema order, so Go writes the same bytes DSH writes
(`testdata/dsh/workspace.json` → pin → `workspace-pinned.json`, built from DSH's storage-json
serialize logic and the spreads in `src/index.ts`; no DSH script was run).

## Deviations

1. Zod schemas are hand-written parsers (`ParseWorkspaceRecord`, `ParseWorkspaceDomainState`);
   error texts are not zod's.
2. Concurrency: the promise operation chain is a mutex (`enqueueOperation`); a RWMutex guards state,
   entities and the header index. Entity writes run on the domain write chain via the new
   `storagedomain.KvTable.UpdateE` (DSH's update fn throws the no-op sentinel / move errors).
3. Events: `workspace/session-activity` is an async waterfall whose value is internal; providers use
   `OnSessionActivity`. The parallel events (`session-stop`, `session-archived`,
   `session-unarchiving`) carry a collector as their second argument; providers use
   `OnSessionStop`/`OnSessionArchived`/`OnSessionUnarchiving`, and every participant runs
   concurrently with failures collected (DSH `ctx.parallel` → AggregateError).
4. Filesystem failures are `*FsError` with Node's text (`ENOENT: no such file or directory,
   realpath '<p>'`); `realpath` is `filepath.EvalSymlinks` + `Abs`. A same-path file on
   `mkdir -p` reports `EEXIST`.
5. Optional arguments: `Create(path, "")` and `InsertSessionBefore(id, "")` use `""` for
   `undefined`; `InitializeDefault` returns a nil Workspace for `undefined`.
6. `getSessionHeaders` panics (DSH throws) for an unindexed member, which cannot happen.
7. Ordering ties use Go comparisons where DSH calls `String.prototype.localeCompare`: session-id and
   bootstrap-path tie-breaks (`compareHeaders`, the `newestAt` tie in `bootstrap`,
   `validateStoredState`'s first orphan) compare UTF-16 code units bytewise. Ids are uuids and the
   tie only fires on equal millisecond stamps, so the stored order matches.
8. `TypeError` for a non-fully-qualified path is a plain error with the identical text (no consumer
   switches on the constructor); `new Date(...).toISOString()` is `isoTime` and `Date.parse` is
   `parseISO` (only this package's own ISO-8601 strings are read).
9. Logger lines format a failure with Go `%v` (the message) where DSH interpolates
   `String(error)` (`<name>: <message>`); text-only difference in warnings.
10. The Go listener seam takes a `context.Context` (DSH's listeners have none and own their own
   cancellation); `parallel` runs each participant on its own goroutine with `context.Background()`,
   because a dispatch already admitted outlives the registry call that started it.

## Test coverage notes

Two spec areas stay unported as tests; the behaviour they check is implemented and reachable.
- The storage-fault injection cases (`selectiveFailureBackend`: bootstrap record/marker write and
  rollback failures, create/delete rollback aggregates). They need a per-write fault seam in the
  storage backend, which this port's `storagejson` backend does not expose; the rollback paths are
  transcribed from `src/index.ts` and exercised only through the pending-marker recovery test.
- The lazy-live-session cases (`liveSessions` harness option) need a `sessions` stand-in; the port
  reads live sessions through `session.Key`, covered indirectly by `TestInitializeDefault`, which
  boots the real Session store.
