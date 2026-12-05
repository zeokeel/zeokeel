status: done

# PARITY — packages/shell/tool-bash

DSH: `packages/shell/tool-bash` (`@deepseek-ai/dsh-tool-bash`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-tool-bash` → `&Plugin{}` (name
`tool-bash`, inject `tools`, `shell`, `systemPrompt`, `shellEnv`,
`workingDirectory`). Registers the `bash` tool; config `enableRunInBackground`
(true), `promoteOnTimeout` (true). Prompt section `tool:bash` (order
`TOOL_BASH`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `src/render.ts` | `render.go` |
| `src/background.ts` | `background.go` |
| `tests/tools.spec.ts` | `tools_test.go` (rendering, validation, schema, prompt section, disposal, cwd routing), `escalation_test.go` (sandbox escalation), `presentation_test.go` (UI presentation + request shape), `render_test.go` (`renderResult`/`renderJobRead`/`processOutcome`) |
| `tests/background.spec.ts` | `render_test.go` (`processSources`, `ringDelta`, `renderPromoted`, `renderJobRead`), `background_test.go` (foreground-as-jobs), `background_start_test.go` (`processJob`) |
| `tests/background-start.spec.ts` | `background_start_test.go` (6 of 7 cases; the 7th has no Go form, see 偏差 3) |
| `tests/integration.spec.ts` | `integration_test.go` (all 5 cases through the REAL agent loop: nested PTC launch directory, scrubbed `DSH_*` identity, foreground success, non-zero exit, background start-then-collect) |
| — | `sandbox_linux_test.go` (REAL bwrap/Landlock through `sandbox-local` + `sandbox-policy` + `bash-sandbox`: the same command lands inside the workspace and is refused beside it; read-only refuses the workspace write) |
| `locale/*`, `README*` | not ported (docs; brand layer owns locale in M6) |

## 已移植的行为

- `run_in_background` / foreground-as-a-job: the call registers with
  `ctx.jobs` at its start, the wait returns the foreground result (record
  removed) or a promoted hand-over, and an outside kill reaches the model as
  `[stopped: …]`. Also the registry-refuses-admission fallback (deadline kill +
  a warn), the dynamic registration swap while `ctx.jobs` loads/unloads, the
  `run_in_background`-unavailable error when no registry is composed, and the
  pre-aborted background call.
- Sandbox escalation: advertisement gating, the pairing rules, the fail-closed
  `ApproveEscalation` sequence (`no approval service` / `no agent to route` /
  `no approval channel` / rejected / cancelled), the approved wider retry for
  foreground and background, and widening evaluated against the session
  override.
- Rendering: `renderResult` (stderr section, truncation notice with the spill
  path, timeout/stopped/signal/exit markers in DSH order, `[exit code: null]`
  for a null exit), `renderJobRead`, `renderPromoted`, `processOutcome` (with
  sandbox facts), `ringDelta`.
- Schema and presentation: property order (`description`, `command`,
  `timeoutMs`, `workdir`, optional `run_in_background`, optional
  `sandbox_permissions`/`justification`), the three-branch `oneOf` output
  schema, the terminal/generic cards, and the exit-status round-trip.
- Session cwd routing: default to the agent's session directory, absolute
  override, relative override resolved against it, per-session isolation.

## 偏离

1. **Promoted detection in `presentResult`.** DSH reads
   `result.value.kind === 'promoted'`; the Go `ToolResult` carries only the
   rendered content and the presentation meta (cwd), so the presenter
   recognizes the shape by the tail marker `renderPromoted` alone emits
   (`[still running after <n>ms; moved to background job <id>]`). A
   `run_in_background` ack and an error are still detected from the arguments
   and `IsError` exactly as DSH does.
2. **`processJob`'s published handle is mutex-guarded.** The registry pump
   reads the process (and its streams) from another goroutine; DSH relies on
   its single-threaded event loop. Same lifetime, same observable behavior.
3. **`process.kill()` cannot throw in Go.** `ShellProcess.Kill()` returns a
   bool, so the `background-start.spec.ts` case "joins a late process even
   when its termination request throws" has no Go analogue and is not ported.
4. **The exhaustiveness backstop** is pinned on `sandbox.ApproveEscalation`
   with a rogue approver instead of replacing `ctx.approval.request`: the Go
   approval service normalizes an unknown outcome to `unavailable` before it
   leaves the service (as DSH's own `decide` does), so the switch is only
   reachable one layer lower.
5. **`isAbsolute` / relative join** use the POSIX `node:path` dialect (a
   leading `/`, `sep` = `/`) because this tool always runs `bash` on POSIX.
   `tool-pwsh` uses the Windows-resolving variant, as DSH does.
6. The escalation parameter descriptions are the shared
   `sandbox.SandboxPermissionsDescription("command")` text, byte-identical to
   DSH.

7. **修掉的真缺陷（2026-12-03）**：`execute` 原来在促销（promote）分支里直接改写
   `request.OnExpiry = shell.ExpiryNone` 再 `Resolve`，DSH 则是
   `ctx.shell.resolve({ ...request, onExpiry: 'none' })`（请求本身不变）。因此当
   registry 拒绝登记、回落到前台 deadline kill 时，`OnExpiry` 仍是 `none`，
   `timeoutMs` 形同虚设（命令不会被杀，只在自然结束后返回，且没有 timeout 标记）。
   现改为各自 resolve 一份副本（`background` / `promoted`），回退路径保留
   executor 的默认 `OnExpiry`。`tool-pwsh` 是逐行孪生实现，同一处已同步修复；
   回归用例即上面那条 `TestRunsUnderTheDeadlineKillWhenTheRegistryRefusesTheJob`
   （修复前该用例耗时 30s 并返回无标记输出）。

## 未移植

无。原先列出的四项已全部补齐：`tests/integration.spec.ts` 的 5 例 → `integration_test.go`
（真实 `agentLoop` + `agent-loop-testkit.MockAdapter`；第 1 例把 `tool-registry-ptc` 挂在
Agent 作用域上，用自写的 `BashBindingRuntime` 调 `tools.bash` 绑定，断言
`tool/ptc-dispatch` 的 `meta.cwd` 与 content 是嵌套启动目录，而 Session cwd 已改回根目录）；
`never spawns the process when tasks.start preflight throws` →
`TestNoJobControllerNeverSpawnsTheProcess`（挂 `jobs-local` 但不挂 `tool-jobs`：registry 在、
controller 不在，用 `touch` 标记文件证明进程从未启动）；`runs under the deadline kill when the
registry refuses the job at its start` → `TestRunsUnderTheDeadlineKillWhenTheRegistryRefusesTheJob`
（先用 `ctx.jobs.start` 塞满每 owner 10 个 running job，超时后登记被拒 → 前台 deadline kill）；
`a coded preparation failure keeps its name and code through the job path` →
`TestACodedPreparationFailureKeepsItsNameAndCode`（假 executor 返回 `SandboxUnavailableError`）；
`leaves the job listed when its process outlives the abort wait` →
`TestLeavesTheJobListedWhenItsProcessOutlivesTheAbortWait`（`Kill` 立即确认、`Done` 延迟结算的
句柄：job 保持 `stopping`，随后才 `killed`）。顺带修掉一处真缺陷（见偏差 7）。

## 未移植（非宿主行为）

- `src/client/**`, `*.tsx`, `locale/*`, `README*`, `tsdown.config.ts` — the
  browser bundle and docs; the published DSH frontend packages serve them.
- TypeScript-only assertions (`NodeJS.Signals` typing, `as const`, branded
  `ToolCallId`) — expressed by Go types instead.