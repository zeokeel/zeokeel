status: done

# PARITY — packages/experimental/worktree

DSH: `packages/experimental/worktree` (`@deepseek-ai/dsh-experimental-worktree`). Loader row →
`&Plugin{}` (name `worktrees`, inject `workingDirectory`, `fs`, `subprocess`, `sandbox`,
`sandboxPolicy`, `sessionProjections`), providing `ctx.worktrees` (`Key`,
`*WorktreeService`). The service creates a named Git branch and checkout and moves the calling
Session into it, enters and exits existing checkouts of the pool, restores a removed checkout,
records `plugin:worktree/created` / `plugin:worktree/entered` in the Session log, folds them in the
`worktree` projection (state version 2, wire view = the creation list), loads
`@deepseek-ai/dsh-sandbox-policy-git` as a child plugin, and — where `workspaceRegistry`,
`sessionQuery`, `sessions` and `workingDirectory` exist — reclaims a clean, unreferenced checkout
when the Session that created it is archived (`worktree/cleanup` events, `CleanupOf`). Config
schema and defaults (`retainOnArchive` volatile, `directory`, `namePrefix`, `gitCommand`,
`nodeCommand`, `timeoutMs`, `graceMs`, `maxOutputBytes`), the settings presentation
(`auto: false`), every error code and every user-visible message are verbatim. Git runs with the
same argv (`-c core.hooksPath=/dev/null -c core.fsmonitor=false`, filter overrides through
`GIT_CONFIG_*`), the same cleared selectors and the same extra environment; directory allocation
runs the same Node program (`nodeCommand --input-type=module -e PREPARE_DIRECTORY`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go` (`PackageName`, registry row), `index.go` (`Plugin`, `Config`, `WorktreeService`, `ExitedWorktree`) |
| `src/types.ts` | `types.go` |
| `src/error.ts` | `error.go` (`WorktreeError`, `WorktreeErrorCodes`, `IsWorktreeError`) |
| `src/name.ts` | `name.go` (`GeneratedWorktreeName`) |
| `src/directory.ts` | `directory.go` (`PrepareDirectory`) |
| `src/projection.ts` | `projection.go` (`WorktreeProjection`, `CreatedRecord`, `EnteredRecord`, `ParseCreatedWorktree`, `WorktreeProjectionState`) |
| `src/process.ts` | `process.go` (`RunCommand`, `ScanCommand`, `ProcessConfig`) |
| `src/removal.ts` | `removal.go` (`CheckoutIdentityOf`, `Registration`, `RemoveCheckout`, `InspectRemoval`, `GitCommands`) |
| `src/archive.ts` | `archive.go` (`WorktreeReclamation`, `EventCleanup`, `OnCleanup`, `CleanupInfo`, `Within`) |
| `tests/harness.ts` | `harness_test.go` |
| `tests/worktree.spec.ts` | `worktree_test.go` (creating/entering, fetching), `restore_test.go` (restoring, validation) |
| `tests/checkout-safety.spec.ts` | `checkout_safety_test.go` |
| `tests/sandbox.spec.ts` | `sandbox_test.go` (skipped where the local sandbox is unavailable, as DSH `skipIf`) |
| `tests/process.spec.ts` | `process_test.go` |
| `tests/settings.spec.ts` | `settings_test.go` |
| `tests/archive.spec.ts` | `archive_test.go` |
| `tests/removal.spec.ts` | `removal_test.go` |
| `locale/*.json`, `README*` | — (frontend/package metadata) |

## Deviations

1. Optional request fields are pointers (`CreateWorktreeRequest.Name/From/Fetch`,
   `EnteredWorktree.Branch`) with `omitempty`, so the JSON of records and results is the DSH
   shape (`branch` absent on a detached HEAD). `Exit` returns `ExitedWorktree`, one struct for
   DSH's `CreatedWorktree | EnteredWorktree` union whose JSON is either shape.
2. Methods take a `context.Context` where DSH takes an optional `AbortSignal`; a cancellation cause
   is the abort reason. The service's `AbortSignal.any([lifetime, signal])` is a context derived
   from the caller with the lifetime joined through `context.AfterFunc`. DSH's `AbortError` name
   on a retained-artifact failure is kept as identity instead: the wrapping error unwraps to the
   original, so `errors.Is(err, reason)` holds exactly where DSH reports `AbortError`.
3. `retainedFailure` rebuilds a `WorktreeError` with its code, any other `HarnessError` subtype
   as a plain `HarnessError` with the same name and code, and wraps anything else — the same
   routing DSH documents.
4. The pending-operation set the disposal awaits is a counter that refuses new work once the
   disposal began (a `sync.WaitGroup` may not grow while waited on); the per-path lock
   (`exclusiveCheckout`) is a channel chain instead of a promise chain. Order and exclusivity are
   the same.
5. `ScanCommand` splits stdout on NUL bytes and decodes each field as UTF-8 with replacement,
   which is what Node's `setEncoding('utf8')` followed by `split('\0')` yields.
6. Projection payloads are validated with hand-written strict checks equivalent to the zod
   schemas (`.strict()`, `min(1)` strings, optional `branch`).
7. Tests: `vi.spyOn` seams become wrapping providers in `harness_test.go` (filesystem with
   observed `lstat`/`resolve`, subprocess runtime with a replaceable `resolveExecutable` and
   counted/wrapped spawns, a recording sandbox); `archive.go` keeps three package-variable seams
   (`listSessions`, `observeSession`, `removeCheckoutStep`) for DSH's spies on the Session
   query and the removal step — production values are the real functions. `vi.spyOn(ctx.workingDirectory, 'set')` is a
   `working-directory/access` listener that fails the move, which is how `set` fails in Go too.
   Filter fixtures are shell scripts where DSH wrote Node scripts. DSH's string abort reason
   (`'caller stopped'`) has no Go counterpart — causes are errors — so that variant runs with
   `context.Canceled`. The test binary sets `LC_ALL=C` so Git's diagnostics are English, as on CI.

## Not ported

无。
