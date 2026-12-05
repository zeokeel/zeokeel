status: done

# PARITY — packages/shell/pwsh-local

DSH: `packages/shell/pwsh-local` (`@deepseek-ai/dsh-pwsh-local` v0.2.3-alpha.3).
Registry name `@deepseek-ai/dsh-pwsh-local` (plugin `PwshLocalExecutor`, injects `subprocess`,
provides `ctx.shell`). Not a base-profile row; not blank-imported in `apps/cli/plugins.go`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `src/resolve.ts` | `resolve.go` |
| `tests/executor.spec.ts`, `tests/settings.spec.ts` | `pwsh_test.go` |

## Deviations

1. DSH duplicates bash-local's executor call-for-call; Go reuses `bashlocal.Engine` /
   `bashlocal.NewExecutor` with the `pwsh-local` prefix and this package's `ENV_OVERRIDES`
   (no `TERM`). All messages carry the `pwsh-local:` prefix as in DSH.
2. `candidateExists` also accepts a Go `ModeIrregular` non-directory entry: Go reports a Store app
   execution alias (non-symlink reparse point) as irregular where Node reports a file or symlink.
3. `ResolvePwshPath(configured, env, platform)`: `""` configured = undefined, nil env = process
   env, `""` platform = this host (node names: `win32`, `linux`, `darwin`).
4. Real-pwsh suites skip when `pwsh` is not on PATH (as DSH's `describe.skipIf(!hasPwsh)`); only
   one smoke run is ported for that case — the shared engine's real-process behaviour is covered
   by bash-local's suite. Pure resolution, spawn-construction and fake-backend suites run everywhere.
5. Volatile live updates: see bash-local deviation 4.
