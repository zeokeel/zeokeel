status: done

# PARITY — packages/api/workspace-files

DSH: `packages/api/workspace-files` (`@deepseek-ai/dsh-api-workspace-files` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-api-workspace-files` (bundle/web-app `workspace-files`) — registered in `package.go`,
blank-imported in `apps/cli/plugins.go`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`WorkspaceFiles`, `Config`/`ConfigSchema`, `cutPage`, gates, `Plugin`, Remote methods, `workspaceFileScope` lookup) |
| `src/types.ts` | `types.go` |
| `src/search.ts` | `search.go` (`SearchWorkspace`) |
| `src/descent.ts` | `descent.go` (`WorkspaceDescent`) |
| `src/changes.ts` | `changes.go` (`WorkspaceChangeFeed`) |
| — | `seams.go` (Go-only consumer seams, see 1) |
| `src/client/**` | not ported (browser code) |
| `tests/read.spec.ts`, `stat.spec.ts` | `read_test.go` |
| `tests/read-bytes.spec.ts`, `read-all.spec.ts` | `read_bytes_test.go` |
| `tests/list.spec.ts`, `descent.spec.ts` | `list_test.go` (descent cases verbatim) |
| `tests/search.spec.ts`, `search-harness.ts` | `search_test.go` (matching, exclusions, hidden, ignore files, caps, launch failure, cancellation, deadline, config defaults) |
| `tests/search-rg.spec.ts` | `search_rg_test.go` (every case; see 8 for the fixture) |
| `tests/changes.spec.ts` | `changes_test.go` (ready/change/absent, filtering, unsupported watch, watcher failure, outside/descending directories, cancellation, fiber disposal) |
| `tests/binary-rpc.spec.ts`, `scope.spec.ts` | `e2e_test.go` (every Remote method through the real Gateway; readBytes multipart; live/stored/fallback scope) |
| `tests/harness.ts` | `harness_test.go` + `localfs_test.go` (local-disk `dshfs.FileSystem` fixture with test knobs: chunk size, hidden sizes, watch failure, watch counting); `fslocal_test.go` runs the service over the real dsh-fs-local |

## Deviations

1. **Consumer seams (`seams.go`).** `ctx.fs` uses dsh-fs directly: `FsTarget`/`FsInfo`/`FsPathInfo`/
   `FsDirEntry`/`FileSystem` are aliases of `packages/fs/fs` types and the key is `dshfs.Key`;
   `fs/observed` listeners expect a `dshfs.FsTarget` first argument. `ctx.sandboxPolicy` is the
   ported `packages/sandbox/sandbox-policy` (`sandboxpolicy.Key`;
   `Resolve(SandboxPolicyRequest{Session}).WorkspaceRoot` on the live session). The not-yet-ported
   `sessionProjectionCache` remains a Go interface (`SessionProjectionCache`) read through an
   unexported key under the DSH service name; `cachedSnapshot(header, ['workingDirectory'])` is
   `CachedWorkingDirectory(header)`. The wire `version` is the `FsVersion` string.
2. `AbortSignal` is `context.Context`; cancellation returns `context.Cause(signal)`. `streamText`
   is an `iter.Seq2[string, error]`. dsh-fs failure codes are read through `ErrorCode()`
   (`dsherror.CodeOf` / `Coded`), matching DSH's code-only recognition.
3. Wire numbers in `range` are decoded as `float64` and validated by `integerAtLeast` (same
   messages); byte counts use Go UTF-8 lengths (DSH `Buffer.byteLength`; differs only for lone
   surrogates split across chunks).
4. `String(cause)` in the search launch failure is rendered `<ErrorName()>: <message>` (default
   `Error`). Match sorting compares paths bytewise (JS compares UTF-16 code units).
5. `relativePath` reimplements `posix.resolve` (`path.Join`) and `win32.resolve`/`dirname` for
   drive, UNC and rooted spellings.
6. The `workspaceFileScope` lookup resolves with the Gateway signal; DSH registers it under
   `ctx.inject(['sessions','typert'])` — here the plugin already injects both.
7. Search needs ripgrep: the sidecar beside the executable or `rg` on PATH (`packages/util/ripgrep`
   deviation). The rg-backed tests skip when none resolves.
8. `tests/search-rg.spec.ts` is rewritten against two fixtures. Cases that need control over rg's
   exit facts, stderr text or visitation order use `fakeRGRuntime` (`search_rg_test.go`): a
   `subprocess.Runtime` that swaps the resolved executable for a generated `/bin/sh` script and
   keeps the real local provider, so pipes, collected stderr, exit codes and termination are the
   real ones; `Done`/`Stdout`/`Terminate` wrappers supply canned exit facts, a stdout-arrival abort
   and termination counts, like DSH's `vi.spyOn(ctx.subprocess, 'spawn')` mocks. The link, ignore
   and glob-quoting cases *are* rg's own filesystem behaviour, so they run real ripgrep as DSH does.
   Deviation: the unreadable-directory case (`exit 2` from a `chmod 0` directory) cannot run as
   root, exactly as DSH's `skipIf(process.getuid?.() === 0)`; the exit-2 classification it checks
   is covered deterministically by the fake-runtime case.

## Not ported

None. `tests/search-rg.spec.ts` is now rewritten in `search_rg_test.go` (fixtures in 8); the one
case that cannot run as root is an environment skip, not a missing implementation.

## Not ported (not host behavior)

- `src/client/**` and `*.client.spec.ts` (browser code).
