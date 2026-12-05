status: done

# PARITY — packages/shell/tool-pwsh-persistent

DSH: `packages/shell/tool-pwsh-persistent` (`@deepseek-ai/dsh-tool-pwsh-persistent`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-tool-pwsh-persistent` → `&Plugin{}` (name
`tool-pwsh-persistent`, inject `tools`, `terminals`, `workingDirectory`). Registers the `pwsh`
tool. Like DSH, the source is a deliberate mirror of `tool-bash-persistent` (no init send;
backtick-quoted `Invoke-Expression` wrapper; echoed-wrapper stripping; padded status digits;
`[exit code: N]` only for non-zero; no timeout status trailer).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `tests/tools.spec.ts` | `tools_test.go` (all cases, scripted backend; no pwsh needed) |
| `tests/loader-composition.spec.ts` | `composition_test.go` — skipped when pwsh cannot run (as DSH `skipIf(!hasPwsh)`); pwsh is not installed on the porting host, so this case has only been compiled and vetted |
| `tests/readiness-timeline.spec.ts`, `tests/readiness-timeline.ts` | not ported: a test-only diagnostic recorder (sanitizer/foreground/write timeline printed when the composition test fails) over DSH's subprocess terminal handles; the Go composition test records only the settle reasons |
| `locale/*`, `README*` | not ported (docs) |

## Deviations

Same as `packages/shell/tool-bash-persistent/PARITY.md` (blocking calls, signal combination,
`terminalsAPI` test seam, direct mounting instead of a Loader file, UTF-16 lengths).

## Sandbox-mode fence (AUDIT-2026-12-03 #1)

Same owner-scoped PTY reuse, so the same escape existed here. The fence is
installed by the shared `terminal-bash` backend (`BashTerminalBackend.Spawn` →
`ensureSandboxModeFence`, module state per owner) for both dialects, and the veto
runs as a pre-commit check on the Session
(`packages/core/session/append_veto.go`); the refusal text is DSH's verbatim:

`cannot change sandbox mode from "<current>" to "<next>" while persistent terminal sessions are open or being created; wait for creation to settle and close them first`

Covered by `terminal-bash` `TestSandboxModeFence*` (real PTY) and
`tool-bash-persistent` `TestModeFenceBlocksThePersistentShellEscape` (real bwrap
through the shared backend). No real `pwsh` run exists on this host, so the pwsh
dialect of the same backend path is exercised only by the scripted tests plus
the pwsh composition test (skipped without pwsh) — recorded, not hidden.

Semantics (identical to `tool-bash-persistent`): a mode equal to the effective
one is not a change and commits (logged as one `sandbox/mode` event), tightening
is refused, and the live shell is untouched by a refusal.

Deviations (Go-only lifetime, both in `terminal-bash`, not this package): the
fence table holds the owner until `dropSandboxModeFence` (only tests call it;
DSH's `WeakMap` is collected), and the veto is registered on the Session rather
than on the owner's fiber, so it keeps fencing until the session is disposed
after the owner unloads (fail-closed, not identical). Reported to the
coordinator.
