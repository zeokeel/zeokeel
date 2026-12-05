status: done

# PARITY — packages/experimental/hooks-codex

DSH: `packages/experimental/hooks-codex` (`@deepseek-ai/dsh-hooks-codex` v0.2.3-alpha.3).

同族的 Codex 方言桥：跑 Codex `hooks.json` 的子集（五个事件），负责 Codex 形状的载荷、regex-only matcher、
只用阻断类 decision。共享执行与解析在 `packages/experimental/hook-protocol`。

**Loader 行名（供 `apps/cli/plugins.go` 接线）**：`@deepseek-ai/dsh-hooks-codex`；
`name = "hooks-codex"`，`inject = ['shell', 'agents', 'workingDirectory']`。
无服务键、无 Remote 方法、无前端半边。

## 与 Claude Code 方言的关键差异（DSH 设计如此，逐条照抄）

| 差异 | Claude Code 桥 | Codex 桥 |
| --- | --- | --- |
| 事件集 | 7（+`SubagentStart`/`SubagentStop`） | 5（`PreToolUse`/`PostToolUse`/`SessionStart`/`UserPromptSubmit`/`Stop`） |
| matcher | `[A-Za-z0-9_\|]+` 走字面量（pipe 拆分精确匹配），否则 regex | **一律**非锚定 regex |
| 命令替换 | `${CLAUDE_PLUGIN_ROOT}` / `${CLAUDE_PROJECT_DIR}` 在解析期替换 | **无**任何替换（交给 shell 展开） |
| 环境变量 | 额外导出 `CLAUDE_PROJECT_DIR` | 不额外导出任何变量 |
| stdin 结尾 | 带尾随换行 | **不带**尾随换行 |
| 载荷 | `transcript_path: ""`、无 `model`/`permission_mode` | `transcript_path: null`、每个事件都带 `model`、`permission_mode: "default"` |
| turn 字段 | 无 | 回合内事件带 `turn_id`（字符串） |
| `tool_input` | 调用的完整参数对象 | `{ command: <command 参数或 ""> }` |
| decision | `deny`/`allow`/`ask`、`block`、`continue:false` | **只**认阻断（`deny` → pre-execute deny / post-execute block），allow/ask 不映射 |
| 纯文本 stdout | 不做上下文（必须走 `hookSpecificOutput`） | `SessionStart`/`UserPromptSubmit` 的**干净**纯文本 stdout 直接成为 `additionalContext` |
| 跳过原因 | `unsupported "<type>" hook`（非 command） | `unsupported "<type>" hook` + `async hook`（`async:true`） |
| 超时键 | `timeout` | `timeout` 或 `timeoutSec` 别名 |
| 生命周期点 | SessionStart + SubagentStart/Stop（后两者 detached） | 只有 SessionStart detached |

| DSH file | Go file |
| --- | --- |
| `src/config.ts` | `config.go` |
| `src/index.ts` | `index.go` |
| — | `package.go`（`PackageName` + `registry.Register`） |
| `tests/config.spec.ts` | `config_test.go` |
| `tests/bridge.spec.ts` | `bridge_test.go`（组合与夹具在 `harness_test.go`） |
| `tests/coverage-cases.ts` | `coverage_cases_test.go` |
| `tests/coverage-prompt.spec.ts` | `coverage_prompt_test.go` |
| `tests/coverage-post-tool.spec.ts` | `coverage_post_tool_test.go` |
| `tests/coverage-result-shape.spec.ts` | `coverage_result_shape_test.go` |
| — | `process_posix_test.go` / `process_windows_test.go`（`kill(pid,0)` 存活性探针的按平台实现） |
| `README*`、`README.i18n.yaml`、`locale/*.json`、`package.json`、`tsconfig.json` | —（文档 / 构建与本地化元数据） |

## API

| DSH | Go |
| --- | --- |
| `name` / `inject` / `Config` / `apply` | `Name` / `Inject` / `Config` + `ConfigSchema` / `Apply`（插件形态：`Plugin.Name/Inject/ConfigSchema/Activate`） |
| `parseCodexConfig(raw)` | `ParseCodexConfig(raw any) (ParsedCodexConfig, error)` |
| `CODEX_EVENTS` | `CodexEvents` |
| `CodexHookConfig` / `SkippedHook` / `ParsedCodexConfig` | 同名类型 |
| `CONTEXT_SOURCE = {kind:'hooks-codex'}` | `SourceKind = "hooks-codex"` |

配置 schema 逐键一致（`configPath` 必填、`model` 默认 `""`、`defaultTimeoutMs` 默认 600000、
`stderrSummaryMaxChars` 默认 500），可选值用指针承载 DSH 的 `undefined`。
会话事件 `hook/invoked`、`hook/result` 由 `hook-protocol` 写入（`dialect: "codex"`）。

拦截点接线：`agent/created`→`SessionStart`（detached，await）、`agent/pre-step`→`UserPromptSubmit`、
`tools/pre-execute`→`PreToolUse`、`tools/post-execute`→`PostToolUse`、`agent/turn-stopping`→`Stop`
（`coreagent.OnCreated/OnPreStep/OnTurnStopping`、`tools.OnPreExecute/OnPostExecute`）。

## 偏差

- **`AbortSignal` → `context.Context`；`AbortSignal.any([a,b])` → `mergeContexts(a, b)`**：Go 没有可组合的
  signal。为什么 Go 只能这样：语言层没有该原语。用户可见后果：取消仍是协作式的；桥把合并后的 context 传给
  `workingDirectory.Ensure` 与 `RunHook`，桥卸载仍会杀掉在途 hook 进程。
- **`ctx.effect(() => () => detached.drain())` → `ctx.EffectLabeled(…{CleanupOf(drain)})`**：内核 disposer 是
  同步 cleanup。为什么 Go 只能这样：没有 Promise 化 disposer。用户可见后果：fiber 卸载时同步排空在途
  SessionStart hook（返回即已被杀并回收）。
- **`detached.track(promise); await run` → `Track(func() error)` + settle channel**：同上（没有可移交的在途
  句柄）。用户可见后果：SessionStart 仍在创建完成前生效，卸载仍会中止并等待它结束。
- **配置的原始值类型**：`ParseCodexConfig` 接受 `*sf.Object`（`sf.ParseJSON` 的 JS 形状）与 Go 的
  `map[string]any`，数字接受 `float64`/`int`/`json.Number`。为什么 Go 只能这样：Go 没有单一 JS 值类型，
  配置入口是 Go 侧边界。用户可见后果：无——桥读文件时始终走 `sf.ParseJSON`。
- **配置读/解析失败的日志文案**：DSH 用 `String(error)`，Go 用 `%v`。为什么 Go 只能这样：Node 与 Go 的错误
  渲染不同。用户可见后果：`hooks-codex: could not load hook config "…"` 与「— no hooks registered」逐字
  保留，中间原文是 Go 措辞；行为（不注册 hook、继续启动）一致。
- **matcher 正则用 RE2**（继承 `hook-protocol` 的已记录偏差）：后向引用 / lookaround 在 Go 判非法，整份配置
  不注册并记 `invalid codex regex matcher … on event …`。用户可见后果：这类 hooks.json 会明确报错而不是
  静默失效。
- **`stderrSummaryMaxChars` 的 NaN 只在 schema 旁路下走 DSH 文案**：Go 的配置解码走 JSON 往返，
  `encoding/json` 拒绝 NaN。为什么 Go 只能这样：JSON 没有 NaN 字面量。用户可见后果：真实 `hooks.json`
  无法出现 NaN；`0` / 负数 / 小数 三条仍是 DSH 原文案。
- **`process.cwd()` 失败返回 `""`**：DSH 抛错。为什么 Go 只能这样：`os.Getwd()` 返回 `error`。用户可见后果：
  极端情况下 payload 的 `cwd` 是空串，而不是整轮失败。
- **`handlerCounter` → `atomic.Uint64`**：DSH 是模块级 `let`。为什么 Go 只能这样：多 goroutine 加载。用户
  可见后果：id 形状 `codex:<point>:<n>` 不变，数值本来就不跨进程稳定。
- **可选字段的「缺失」表示**：`systemMessage !== undefined` → `SystemMessage != ""`；`turn !== undefined` →
  `Turn *int`；`output.exitCode === 0` → `ExitCode != nil && *ExitCode == 0`（DSH 里 `undefined === 0` 为假，
  语义等价）。为什么 Go 只能这样：没有 `undefined`。用户可见后果：无。
- **`last_assistant_message: null`**：DSH 的 Stop 载荷显式写 `null`；Go 用 `sf.NewObject("last_assistant_message", nil)`
  写出 JSON `null`（不是省略键），逐字节一致。
- **服务解析**：`ctx.shell` / `ctx.agents` / `ctx.workingDirectory` 在 `Apply` 里显式 `cordis.Get`，缺失时返回
  error。为什么 Go 只能这样：Go 的服务读取是 `(value, ok)`。用户可见后果：Loader 形态下永不触发（`inject`
  已要求这三个服务）；只有绕过 Loader/schema 直接 `Apply` 且组合缺服务时才会提前失败。
- **测试机制对应**：DSH 用 `vi.spyOn(workingDirectory, 'ensure')`、`vi.spyOn(agent, 'inject')`、替换
  `ctx.shell.execute`；Go 分别改为「删掉真实目录后调用仍成功（另有正对照）」、「registry announcement +
  会抛错的替身 agent」、「组合里挂 Execute 必失败的 executor」。DSH 的 `workingDirectory` 夹具是普通协作者
  对象，Go 挂真 owner 会多出一条 `runtime-context` 来源的 user/message，因此「注入了哪些上下文」的断言按
  来源 kind 过滤。

## 未移植

无。

## 未移植（非宿主行为）

- `src/index.ts` 的 `declare module` 类型增强（`MessageSourceMap['hooks-codex']`）：类型层，运行期不存在；
  Go 用 `SourceKind` 常量承载同一取值。
- `src/index.ts` 的 `TODO(per-session-hook-config)` / `TODO(stop-loop-guard)` / `TODO(hook-continue-false)`：
  原样保留为注释，行为与 DSH 相同（未实现）。
- `README*`、`README.i18n.yaml`、`locale/*.json`、`package.json`、`tsconfig.json`：文档与构建/本地化元数据。
- DSH 的 `expectTypeOf` 类型断言与 `Loader.unwrapExports` 导出形状守卫：Go 用
  `TestThePluginHasTheNamespaceShapeTheLoaderNeeds` 断言 `Name`/`Inject`/`ConfigSchema`/`PackageName`。