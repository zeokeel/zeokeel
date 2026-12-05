status: done

# PARITY — packages/shell/tool-bash-persistent

DSH: `packages/shell/tool-bash-persistent` (`@deepseek-ai/dsh-tool-bash-persistent`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-tool-bash-persistent` → `&Plugin{}` (name
`tool-bash-persistent`, inject `tools`, `terminals`, `workingDirectory`). Registers the `bash`
tool; config `backendType` (`shell`), `timeoutMs` (300000), `maxOutputChars` (16000),
`description`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `tests/tools.spec.ts` | `tools_test.go` (all cases; scripted backend on the real `terminals`, tools runtime, native root, and working-directory services) |
| `tests/loader-composition.spec.ts` | `composition_unix_test.go` (same rows and configs mounted directly; every case) |
| — | `composition_unix_test.go` `TestRealBashEchoHi`; `sandbox_linux_test.go` (real sandbox-local with bwrap, and with Landlock forced; read-only and workspace-write; denied writes leave no file, allowed writes land, confinement persists across calls) |
| `locale/*`, `README*` | not ported (docs) |

## Deviations

1. **Promises → blocking calls.** The per-owner shell cache is a `shellEntry` with a `done`
   channel; the per-owner queue is a chain of channels. Disposal aborts creation, waits for
   in-flight creations, then kills live shells (effect cleanup; a close failure is logged
   because Go effect cleanups cannot reject).
2. **`AbortSignal.any([signal, lifecycle])`** is a child of the caller signal (synchronous, keeps
   the cause) plus an `AfterFunc` on the lifecycle. The command deadline (`util/timeout`)
   propagates upstream cancellation through an `AfterFunc`, so cancellation reaches the backend
   asynchronously; the two spawn-cancellation tests wait for the backend signal before
   returning, where DSH relies on synchronous propagation.
3. **Test seam.** DSH spies on `ctx.terminals.startSend`/`kill`; the plugin reaches
   `ctx.terminals` through an internal `terminalsAPI` interface that package tests wrap
   (`Plugin.wrapTerminals`, unexported). Dispatch observation uses `tools.OnExecute`.
4. **Loader composition** is mounted plugin-by-plugin instead of through a `cordis.yml` Loader
   (same rows). Bounds differ: terminal-bash `timeoutMs` 20000 (DSH 2000), tool `timeoutMs`
   30000 (DSH 5000), and `idleSilenceMs` 3000 (DSH 30000). DSH pins silence beyond the send
   bound to prove the prompt fast path; the Go terminal-bash startup occasionally misses the
   first prompt under `-race` (about 2 in 15 runs; its own `TestE2ECreateWriteEchoHiAndReadBack`
   flakes the same way), and only the silence tier recovers that.
5. JS string lengths are UTF-16 code units (`utf16Len`); clipping uses
   `TruncateWithoutSplittingSurrogatePair`. `randomUUID` is a local RFC 4122 v4 generator.

## Sandbox-mode fence (AUDIT-2026-12-03 #1)

This tool reuses one PTY per owner, so a shell spawned under `danger-full-access`
would keep running after the user tightened the session to `read-only`. DSH
prevents that in `terminal-bash`: `ensureSandboxModeFence` throws from a global
`internal/dispatch` listener so the `sandbox/mode` event never commits while the
owner has an open or still-creating PTY. The port is now complete on that path,
outside this package:

- `packages/terminal/terminal-bash/fence.go` installs/refreshes the per-owner
  fence from `BashTerminalBackend.Spawn` (module state, surviving backend
  disposal like DSH's `WeakMap<Agent, …>`), and compares
  `event.data.mode` with `sandboxPolicy.overrideOf(session) ?? defaultMode`
  before consulting `terminals.hasOwnerActivity(owner)`.
- `packages/core/session/append_veto.go` is the Go equivalent of the throwing
  dispatch hook: a pre-commit veto that runs after the candidate is built and
  before the log changes, so a refusal leaves the log, the projection and the
  live shell untouched.
- The refusal text is DSH's verbatim:
  `cannot change sandbox mode from "<current>" to "<next>" while persistent terminal sessions are open or being created; wait for creation to settle and close them first`.

Coverage: `terminal-bash` `TestSandboxModeFenceRefusesChangeWhileTerminalOpen`,
`TestSandboxModeFenceIgnoresUnrelatedSessionsAndIdleOwners`,
`TestSandboxModeFenceSurvivesBackendDisposal`,
`TestSandboxModeFenceCoversUnpublishedSpawn`; this package adds
`TestModeFenceBlocksThePersistentShellEscape` (real bwrap: the unconfined shell
can write outside the workspace, the switch to `read-only` is refused with the
message above and nothing is committed, the shell stays usable, and after
`exit` the switch commits and the next shell is confined).

Also `TestFenceAllowsRepeatingTheCurrentModeWithTheShellOpen` pins the two fence
predicates DSH asserts: with the shell open, setting the mode that is already
effective is not a change (it commits and logs one `sandbox/mode` event), while
tightening it is refused and leaves the override untouched.

Deviations (Go-only lifetime, both in `terminal-bash`, not this package):
1. DSH's fence table is a `WeakMap` collected with the Agent; the Go map keeps
   the owner alive after disposal because only tests call
   `dropSandboxModeFence`. Releasing it from the agent teardown path needs a
   hook in `terminal-bash` — reported to the coordinator.
2. DSH's listener lives on the owner's fiber (`{global: true}` on `owner.ctx`),
   so it disappears when that fiber unloads; the Go veto is registered on the
   Session, so it keeps fencing until the session is disposed. Acceptable
   (fail-closed) but not identical.
