status: done

# PARITY — packages/shell/pwsh-sandbox

DSH: `packages/shell/pwsh-sandbox` (`@deepseek-ai/dsh-pwsh-sandbox` v0.2.3-alpha.3).
Loader row: profile `bundle/base` id `pwsh-sandbox` → registry name `@deepseek-ai/dsh-pwsh-sandbox`
(plugin `SandboxPwshExecutor`, injects `subprocess`, `sandbox`, `sandboxPolicy`, provides `ctx.shell`;
DSH enables the row only on win32). Blank-imported in `apps/cli/plugins.go`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `src/helpers.ts` | `helpers.go` (re-exports of the identical dsh-sandbox diagnostics) |
| `tests/sandbox.spec.ts` | `sandbox_test.go` |
| `tests/foreground-timeout.spec.ts` | `sandbox_test.go` (`TestPwshPreparationDeadline`, real short deadlines) |
| `tests/acl.e2e.ts` | — Windows ACL runner e2e; not run here (`GOOS=windows go vet`/`test -c` clean) |

## Deviations

1. DSH keeps a call-for-call copy of the bash-sandbox class and of the sandbox diagnostics; Go reuses
   `bashsandbox.Sandboxed` over pwsh-local's engine and argv (`PwshLocalExecutor.Argv`), and the
   helpers re-export `dsh-sandbox`'s functions. Behaviour is the same by construction.
2. pwsh is not installed on the porting host: the cases where DSH only needs pwsh to run a
   passthrough wrap rewrite the wrap to a POSIX runner and run everywhere; the cases that execute
   PowerShell itself skip with a reason, as DSH's `describe.skipIf(!pwshAvailable())` does.
3. See bash-sandbox PARITY 2–5 (handle decoration, unresolved-spec fallback, error strings, deadline
   propagation).
