status: done

# PARITY — packages/subagent/subagent-claude-code

DSH: `packages/subagent/subagent-claude-code`
(`@deepseek-ai/dsh-subagent-claude-code` v0.2.3-alpha.3), 893 宿主 TS 行。Loader
行 → `&Plugin{}`（name `subagent-claude-code`，inject `subagents`、`subprocess`）。
配置 `providerName`（默认 `claude-code`）、`model`（可选）、`env`（默认 `{}`）、
`permissionMode`（`dontAsk`/`acceptEdits`/`auto`/`plan`/`bypassPermissions`，默认
`dontAsk`）、`disposeGraceMs`（默认 3000）。无服务、无 Remote。

| DSH 文件 | Go 文件 |
| --- | --- |
| `src/index.ts` | `index.go`（`Config`/`ConfigSchema`、`ClaudeCodeProvider`、`Plugin`） |
| `src/run.ts` | `run.go`（`PermissionMode`、`ClaudeCodeRunSpec`、`TextTask`、`SuccessfulResult`、`ClaudeStream`、`StartClaudeCodeRun`） |
| `src/process.ts` | `process.go`（`SdkEnvironmentOverlay`、`ClaudeSpawnSpec`） |
| `tests/subagent-claude-code.spec.ts`（1762） | `claude_code_test.go` |

## 已移植的宿主行为

- provider 广告 `NO_START_CAPABILITIES`、`inheritsParentContext = false`、`start`
  入口；cwd 校验失败映射为 `stage: query-start; category: unknown`；grace 必须
  正有限且 ≤ MAX_TIMER_DELAY_MS。
- 任务准入：只接受 text 块、拼接为一条 prompt、全空白即拒绝。
- 结果分类：`success` 且非 `is_error` 且答案非空 → `completed`；
  `error_max_turns`/`error_max_budget_usd`/`error_max_structured_output_retries`→
  `limit`，`error_during_execution`→`product-error`，其它子类型→`unknown`
  （错误信息保留在 cause）；`success` 但 `is_error` 或空答案→`invalid-result`；
  流结束仍无 result→`invalid-result`。
- 无人值守交互：`can_use_tool` 答 `{behavior:'deny', message:...}`，
  MCP elicitation 答 `{action:'decline'}`，user dialog 答
  `{behavior:'cancelled'}`，并记录固定诊断；plan 模式额外禁用 `ExitPlanMode`。
- 环境：`SdkEnvironmentOverlay` 逐字移植（显式值 + 对 scrub 后缺失名打 tombstone）。
- 生命周期：发布后失败按 `query-run`/`process` 分类并附进程事实；处置关协议、
  关 stdin、terminate、whole-range 退出证明，幂等；本地取消立即结算 `aborted`
  并尽力发 `interrupt` 控制请求。

## 未移植用例（非宿主行为 / 环境与测试机制）

> 宿主行为（provider 行、CLI 协议驱动、结果分类、无人值守交互、处置）已完整移植并逐条有 Go 用例。
> 下表是本包 DSH spec 里没有逐条翻译的用例，按类别标注（环境 / 不可表达 / 覆盖在别处 /
> 非宿主行为）：

- **环境（D13）**：`tests/real-product.spec.ts`、`tests/real-deepseek.e2e.ts`、
  `tests/loader-composition.e2e.ts` 需要真实 Claude Code CLI/SDK 与真实凭据，本机无、且不访问外网。
  落地位置：`real_cli_test.go`（`TestRealClaudeCodeCLI`，按 `ZEOKEEL_REAL_CLAUDE_CODE=1` +
  PATH 上的 `claude` 才运行，否则以环境原因跳过并注明）；其断言的分类与生命周期由假 CLI
  （测试二进制自身以 `-test.run=TestFakeClaudeCliMain` 重执行）逐条覆盖。
- **非宿主行为（偏差 1 的 SDK 面）**：`supportedDialogKinds` 声明、`persistSession:false`
  等 SDK 选项没有对应的 CLI 参数面——Go 直接说 CLI 的 stream-json 协议，不经过 Node SDK。
- **不可表达（假时钟）**：处置阶梯的逐级计时（DSH 用 `vi.useFakeTimers()` 推进；Go 用真实
  子进程断言分级结果：EOF 自退 / SIGTERM / SIGKILL，见 `TestDisposeTiers` 与
  `TestClaudeCodeLocalCancellationPrecedence`）。
- **偏差 5 的直接后果**：`consumes the complete stream and keeps the latest strict success`
  依赖 SDK 在 `result` 帧后结束迭代、并可先喂两条 result；Go 读到第一个 `result` 即返回
  （真实 CLI 不会发两条），因此"取最后一个 strict success"无可观察结果。其余三个断言
  （无 result 报 `invalid-result`、`permission_denied` 不改答案、诊断文案）已由
  `spec_more_test.go` 覆盖。

- 本轮新增 `spec_more_test.go`：五种 native permission mode 的 argv 投影（含 plan 的
  `--disallowed-tools AskUserQuestion,ExitPlanMode`、只有 `bypassPermissions` 追加
  `--dangerously-skip-permissions`、可选 `--model`）、stream-json 帧容错（未知帧跳过、
  无 result 帧报 `invalid-result`、`permission_denied` 帧不改答案）、以及两个重叠 run 各自
  独立的 argv 记录与成功面无诊断。
- 仍未逐条翻译：处置阶梯的逐级计时（DSH 用假时钟推进，Go 只断言分级结果）与
  "`result` 帧即终止"下的重复 result 取舍（偏差 5：DSH 取最后一个 strict success，Go 在第一个
  `result` 返回；真实 CLI 不会发两个）。
- 本轮新增 `spec_extra_test.go`：默认值与五种 native permission mode 的配置面、未知 mode/空名拒绝、
  named 实例互不影响、重复 provider 名失败且不替换第一个实例。

## 偏差

1. **官方 `@anthropic-ai/claude-agent-sdk` → 包内 stream-json 客户端**。DSH 的
   `query()` 由 SDK 负责 spawn CLI、编码 stream-json、应答控制请求。Go 宿主没有 Node
   SDK，`run.go` 直接说同一套 CLI 协议：写一条 `{type:'user',message:{content:[text]}}`，
   读 `system`/`assistant`/`result` 帧，并以 `{type:'control_response'}` 应答
   `can_use_tool`/`elicitation`/`dialog` 控制请求（SDK 的三个回调语义不变）。
   `--permission-mode`/`--model`/`--disallowed-tools`/`--dangerously-skip-permissions`
   由本包按配置生成（SDK 的不透明 argv 不在 DSH 源码里）。
2. **CLI 可执行文件**：DSH 由 SDK 解析其自带的 CLI；Go 按 HANDOFF §7 D7 从 PATH
   解析 `claude`，不下载、不随包附带。`ClaudeCodeArgv` 是包级变量，测试替换为假 CLI。
3. **`SpawnedProcess` 投影**：DSH 的 `ManagedClaudeCodeProcess` 实现 SDK 的
   `SpawnedProcess`（EventEmitter + kill/exitCode）。Go 侧没有该接口，`process.go`
   只保留环境投影与 spawn 翻译；进程权威仍是 subprocess seam 的 handle。
4. **`initialize` 控制请求**：SDK 会等待 CLI 的初始化应答；Go 发送但不阻塞（CLI 是否
   应答都不影响后续 prompt），以兼容不带控制协议的 CLI 版本。
5. **`result` 帧即终止**：SDK 的异步迭代在 result 后结束；Go 读到 result 即返回，
   不等待子进程退出（子进程由处置阶梯收回）。
6. **provider 注册随 fiber 释放**：同 codex 包。

## 测试

`claude_code_test.go`：任务准入、结果分类表、环境 overlay、argv 解析、真实子进程
旅程（happy / 七种失败分类 / 无人值守工具请求 / 提前退出 / 预取消 / 本地取消）、
插件行注册与能力/HMR/配置校验。

假二进制 = 测试二进制自身以 `-test.run=TestFakeClaudeCliMain` 重执行，按 CLI 的
stream-json 协议应答（含 control_request 反请求）。
