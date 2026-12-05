status: done

# PARITY — packages/shell/bash-sandbox

DSH: `packages/shell/bash-sandbox` (`@deepseek-ai/dsh-bash-sandbox` v0.2.3-alpha.3).
Loader row: profile `bundle/base` id `bash-sandbox` → registry name `@deepseek-ai/dsh-bash-sandbox`
(plugin `SandboxBashExecutor`, injects `subprocess`, `sandbox`, `sandboxPolicy`, provides `ctx.shell`;
DSH disables the row on win32). Blank-imported in `apps/cli/plugins.go`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` (`SandboxBashExecutor`, shared `Sandboxed` core) |
| `src/helpers.ts` | `helpers.go` |
| `tests/sandbox.spec.ts` | `sandbox_test.go` |
| `tests/partial-landlock.spec.ts` | `partial_landlock_test.go` (real provider + fake POSIX launcher, real runner spawn failures) |
| `tests/foreground-timeout.spec.ts` | `foreground_timeout_test.go` (short real deadlines instead of fake timers) |
| `tests/bwrap.e2e.ts`, `tests/landlock.e2e.ts` | `e2e_linux_test.go` (REAL bwrap / REAL Landlock launcher through `ctx.shell`; each skips with its reason) |
| `tests/seatbelt.e2e.ts` | — macOS only, not run here (`GOOS=darwin go vet`/`test -c` clean) |
| `tests/fixtures/*.ts` | — snapshot-harness fixtures (no Go snapshot runner) |

The real-confinement suites assert DSH's observable behaviour on this host: read-only writes do not
land and stamp `{mode, denied: true, enforcement}`; workspace-write lands inside the root and is denied
beside it; background denials classify at settlement; an escalated `workspace-write` retry lands the
write read-only refused. `TestMain` runs the test binary as the `__dsh-landlock-run` launcher (as
`apps/cli` does).

## Deviations

1. **Shared core.** DSH subclasses `LocalBashExecutor` and `dsh-pwsh-sandbox` mirrors the class
   call-for-call. Go exports the mechanics as `Sandboxed` (over bash-local's `Engine` and its
   `OnProcessDone` hook) and both executors delegate `SandboxMode`/`Resolve`/`Execute` to it.
2. **Handle decoration.** DSH replaces `ex.result` in place; Go returns a wrapper embedding the same
   `*bashlocal.Execution` (facts are keyed by that inner handle, so identity semantics hold).
3. `Execute` on a spec without `SandboxPolicy` (DSH: unchecked cast) resolves the deployment policy
   instead of running unconfined.
4. `String(error)` for SANDBOX_UNAVAILABLE detail is `<ErrorName()|Error>: <message>`; Go spawn errors
   read `fork/exec <argv0>: no such file or directory` rather than Node's `spawn <argv0> ENOENT`
   (tests assert the runner path and the fail-closed code, not Node's wording).
5. The Go deadline signal follows upstream cancellation on a goroutine (DSH `AbortSignal.any` is
   synchronous); tests that settle a pending launch right after the caller abort first wait for the
   spawn signal.
6. The mode-0555 denial case skips as root (DAC does not apply); the real bwrap/Landlock suites cover
   denial classification with real EROFS/EACCES.
7. Tests pin `LC_ALL=C` for confined commands: the denial dialect is English kernel/bash text, and
   this host's ambient locale is not.
