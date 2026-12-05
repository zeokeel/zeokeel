status: done

# PARITY — packages/shell/bash-local

DSH: `packages/shell/bash-local` (`@deepseek-ai/dsh-bash-local` v0.2.3-alpha.3).
Registry name `@deepseek-ai/dsh-bash-local` (plugin `LocalBashExecutor`, injects `subprocess`,
provides `ctx.shell`). Not a row in the base profile (DSH composes `dsh-bash-sandbox` there), so
it is not blank-imported in `apps/cli/plugins.go`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (config, resolve, execute) | `package.go`, `index.go` |
| `src/index.ts` (`executeArgv`, `onProcessDone`, handle) | `execution.go` |
| `tests/executor.spec.ts`, `tests/settings.spec.ts` | `executor_test.go` |

All commands in `executor_test.go` run for real through `subprocess-local` (bash on this host);
the provider-rejection and hanging-backend cases use a fake `subprocess.Runtime` (DSH `vi.spyOn`).

## Deviations

1. The execution mechanics are an exported `Engine` (`ExecuteArgv(spec, argv, prepare, onStarted)`
   plus an `OnProcessDone` hook field) so `pwsh-local` and the future `bash-sandbox` reuse them
   instead of subclassing (DSH: protected methods).
2. `Done()` is a channel and `Result()` blocks (see the shell seam). Provider-failure detail is JS
   `String(error)`: `<ErrorName()>: <message>`, `Error` by default; a panicking `Error()` keeps
   `unprintable provider failure`.
3. Spawn errors come from subprocess-local as Go errors (`fork/exec /usr/bin/bash: no such file or
   directory` for a missing workdir); the spec's `/ENOENT/` assertion uses
   `subprocess.SpawnErrno(err) == "ENOENT"`.
4. Live (volatile) config: the executor reads its `*cosmokit.Volatile` budgets per command exactly
   like DSH, but the Go Loader does not yet hot-update volatiles without remount, so
   `settings.spec.ts` updates the volatile references directly.
5. A NaN numeric config cannot be expressed in Go JSON config; the NaN override cases are tested at
   `Resolve` (request fields) and via volatile updates.

## 2026-12-03 修掉的一处真缺陷（由 `tool-bash` 补 spec 时暴露）

`tool-bash` 的 `TestARunningBackgroundJobIsKillableThroughTheRealJobKill`（真实 job registry +
真实 bash）约 1/5 概率失败：job 结算成 `killed` 但 detail 是 `killed before exit`，而 DSH 期望
`signal: SIGTERM`。根因：`Execution.Kill()` 只把 status 置为 `killed` 就请求终止；当
subprocess-local 的等待以错误（而不是 outcome）结束时，sink 走"本次终止之后拒绝"那条分支，
`proc.signal` 永远是空——终止信号只存在于"请求终止"这一刻。DSH 的进程句柄从 OS 拿到信号，
Go 只能记录自己请求的那个信号。现在 `Kill()` 在 status 仍为 running、signal 为空时写入
`SIGTERM`（即 `Terminate()` 实际发送的信号），detail 因此稳定为 `signal: SIGTERM`。
回归：该用例连跑 10 次全绿（修前稳定复现）；`tool-bash`/`bash-local` 两套件 + `-race` 全绿。
