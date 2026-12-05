status: done

# PARITY — packages/shell/tool-pwsh

DSH: `packages/shell/tool-pwsh` (`@deepseek-ai/dsh-tool-pwsh`
v0.2.3-alpha.3). Loader row `@deepseek-ai/dsh-tool-pwsh` → `&Plugin{}` (name
`tool-pwsh`, inject `tools`, `shell`, `systemPrompt`, `shellEnv`,
`workingDirectory`). Registers the `pwsh` tool (job kind `pwsh`); config
`enableRunInBackground` (true), `promoteOnTimeout` (true). Prompt section
`tool:pwsh` (order `TOOL_PWSH`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `src/render.ts` | `render.go` |
| `src/background.ts` | `background.go` |
| `tests/tools.spec.ts` | `tools_test.go` (registration, validation, execution over the scriptable fake executor, policy stamping, escalation, background, presentation, render markers, byte-exact description), `harness_test.go` (Go-only harness: `executeToolFixture` equivalent, the DSH `FakeBash`/`ConfiningFakeBash` scripted executors) |
| `tests/integration.spec.ts` | `pwsh_windows_test.go` on a Windows runner (`//go:build windows`): the REAL pwsh executor under the tool (see 平台或环境限制) |
| `tests/loader.spec.ts` | `pwsh_windows_test.go`: the row composed by name into a real service stack + agent loop (`TestTheRowComposesIntoARealStackAndRunsPwsh`); the row's `name`/`inject`/config schema are asserted by `tools_test.go` |
| `tests/background.spec.ts`, `tests/background-start.spec.ts` | covered by the shared adaptation and the `tool-bash` suite (see 偏差 1) |
| `locale/*`, `README*` | not ported (docs) |

## 已移植的行为

- Registration: tool name/schema/guidance (`TOOL_PWSH`), foreground-only schema
  without a registry, inject-gated activation, fiber disposal.
- Argument validation (`ValidatePwshArgs`): blank command/description, a
  non-positive `timeoutMs`, unadvertised `run_in_background`, and the
  escalation pairing rules. Unlike the bash twin it does not short-circuit a
  request that repeats the standing mode — the shared approval sequence
  resolves that without prompting, exactly as DSH's pwsh twin does.
- Execution: request built from named args only (command, session cwd,
  timeout, managed `DSH_*`, no trusted-only fields), relative workdir resolved
  with `node:path.resolve` semantics, canonical foreground projection with
  `cwd` before `kind` (DSH's pwsh object order), abort → `TOOL_ABORTED`.
- Per-call sandbox policy: the calling session's resolved policy is stamped on
  the request; the deployment policy is the agentless fallback; the field is
  omitted without a confining executor; a confining executor without
  `ctx.sandboxPolicy` fails the load.
- Sandbox escalation through `ctx.approval`: advertisement (including the
  ConstrainedLanguage/named-pipe clauses), pairing rejection, forced-background
  rejection before the prompt, sandbox-less rejection, the approved wider retry
  for foreground and background, the session-override widening ladder, and the
  fail-closed approvals.
- Background execution: `run_in_background` ack as a `pwsh` job readable
  through the REAL `job_output`, the job-runtime-unavailable error, and the
  `enableRunInBackground: false` opt-out.
- Rendering and presentation: the same marker story as `tool-bash`
  (denial/runner-failure, truncation with spill path, timeout/stopped/signal/
  exit), the terminal/generic cards, and the promoted card.

## 偏差

1. **Shared mechanics instead of DSH's deliberate twins.** DSH ships
   `tool-pwsh` as a call-for-call copy of `tool-bash` (`jscpd:ignore`). The Go
   port keeps each package's entry points, config schema, values and
   validation, but reuses `tool-bash`'s renderer, job adaptation
   (`ProcessOutcome`/`ProcessSources`/`RingDelta`/`ProcessJob`) and output
   schema union — the same choice already made for `pwsh-sandbox` over
   `bash-sandbox`. Wire behavior is unchanged; the duplicated specs
   (`background.spec.ts`, `background-start.spec.ts`) are therefore covered
   once, in `tool-bash`.
2. **Promoted detection in `presentResult`** follows the same Go-only
   substitute as `tool-bash` (the tail marker `renderPromoted` emits), because
   the Go `ToolResult` does not carry the canonical value.
3. **`filepath.IsAbs`/`filepath.Join`** stand in for `node:path`
   `isAbsolute`/`resolve`; they follow the build platform, as `node:path`
   does.
4. **Fixed with its `tool-bash` twin (2026-12-03).** Both twins resolved the
   promotion copy by mutating `request.OnExpiry`, so a refused job admission
   fell back to a foreground run with `onExpiry: none` and the timeout never
   killed anything. DSH resolves a copy (`{ ...request, onExpiry: 'none' }`);
   both Go twins now do the same. Regression case:
   `tool-bash`'s `TestRunsUnderTheDeadlineKillWhenTheRegistryRefusesTheJob`.
5. **`job_output` ownership fencing** is covered by `tool-bash`'s
   `TestABackgroundJobStartedByAnAgentIsRegisteredWithThatAgentAsOwner`; the
   `pwsh` owner path is the same shared job adaptation.

## 未移植

无。宿主行为已全部移植（`tools_test.go` 逐条覆盖 `tools.spec.ts`）；`tests/integration.spec.ts` 与
`tests/loader.spec.ts` 是"需要一个真实 `pwsh` 可执行"的环境限制，2026-12-04 起由 Windows runner
覆盖，见下节。

## 平台或环境限制（B 类）：真实 pwsh

两项都需要一个真实的 `pwsh` 可执行体，实现已就位（`pwsh_windows_test.go`，`//go:build windows`），
证据待首次真机绿：

- `tests/integration.spec.ts`：`pwsh_windows_test.go` 用真实 `pwsh` 执行器跑完整工具链路，
  断言 DSH 的 integration 契约：
  - **argv**：命令作为**单个 argv 元素**（`pwsh -NoLogo -NoProfile -NonInteractive -Command
    <UTF-8 preamble + command>`）传递，`Write-Output 'x"y\z %PATH% $HOME'` 里的引号/反斜杠/百分号
    原样到达 PowerShell，没有被任何 shell 重新分词；`$PSVersionTable.PSVersion.Major` 证明跑的是
    PowerShell 7。
  - **编码**：UTF-8 preamble 使双向字节一致，`héllo 世界 → ok` 原样出现在 stdout。
  - **退出码**：`exit 9` 是结果数据（非 tool error），规范化结果里 `exitCode=9`，文本带
    `[exit code: 9]`，stderr 独立成 `[stderr]` 段；超时被杀死后是 `[timed out after 1500ms]` +
    `exitCode=null`。
  - **cwd**：命令在 session 目录运行，相对 `workdir` 相对 session cwd 解析。
- `tests/loader.spec.ts`：`TestTheRowComposesIntoARealStackAndRunsPwsh` 用真实依赖集
  （jobs-local、tool-jobs、subprocess-local、shell-env、working-directory + agent loop）按行名挂载
  本包，模型的 `pwsh` 调用打到真实 PowerShell 并把输出落进 session 的 tool-result 事件。
  Go 侧没有 DSH 的 "examples 目录 + tsx/lib 双入口" 构建形态，所以这里验的是"行在真实组合里能激活并
  跑通"，不是那个 fixture 进程。

**用户可见后果：** 没有 `pwsh` 的机器上该工具就是不可用的——`pwsh` 工具注册后，执行返回 DSH 的
`sandbox`/spawn 失败形状，模型会看到失败结果而不是一个假成功（DSH 在同样的机器上由 spec 直接
Skip）。有 `pwsh` 的机器（含 Windows、以及装了 PowerShell 7 的 Linux/macOS）行为与 DSH 一致；
本包的 argv 单元素、UTF-8 双向、`exit 9` 数据化、cwd 与超时语义都由同一份 Windows runner 用例钉住。

**证据状态**：`pwsh_windows_test.go` 是 2026-12-04 新增，Linux 上只有 `GOOS=windows go vet`
（干净）；**尚未在 Windows 真机跑过**，首次 `windows-parity` 绿即为证据。运行器缺 `pwsh` 时测试
Skip 并写明 "environment missing"；CI 里 `ZEOKEEL_REQUIRE_PWSH=1` 会把缺 `pwsh` 变成失败（而不是
静默跳过），并由 workflow 的 `ENVIRONMENT MISSING` 注解与真实失败区分开。

## 未移植（非宿主行为）

- `src/client/**`, `*.tsx`, `locale/*`, `README*`, `tsdown.config.ts`.
- TypeScript-only assertions and branded `SessionId`/`ToolCallId` types.