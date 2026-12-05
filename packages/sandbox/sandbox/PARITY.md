status: done

# PARITY — packages/sandbox/sandbox

DSH: `packages/sandbox/sandbox` (`@deepseek-ai/dsh-sandbox` v0.2.3-alpha.3). Seam only — no Loader row.
Service key: `sandbox.Key` (`ctx.sandbox`, interface `SandboxProvider`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `src/roots.ts` | `roots.go`, `realpath_other.go`, `realpath_windows.go`, `access_unix.go`, `access_windows.go` |
| `src/diagnostics.ts` | `diagnostics.go` |
| `src/escalation.ts` | `escalation.go` |
| `src/locales.ts` | `locales.go` |
| `tests/vocabulary.spec.ts`, `roots.spec.ts`, `diagnostics.spec.ts`, `escalation.spec.ts` | `sandbox_test.go` |

## Deviations

1. Errors are returned, not thrown; error classes are structs embedding `*dsherror.HarnessError`
   (name, code, message verbatim).
2. `SandboxPolicy` / `SandboxExecutionPolicy` are one Go struct (DSH: a discriminated union);
   `Confine` takes a `context.Context` in place of `AbortSignal`.
3. Spawn facts (`code`/`syscall`/`path`) are derived from Go `*exec.Error` / `*fs.PathError`
   (`fork/exec`) instead of Node's errno-carrying `Error`; `NodeErrorString` rebuilds Node's
   `Error: ENOENT: no such file or directory, realpath '/x'` text for messages.
4. `runnerProgram` "undefined" is the empty string; exit codes are `*int` (nil = null).
5. Unreachable-variant errors keep DSH's text (`unreachable variant in EscalationOutcome: "x"`).
