status: done

# PARITY — packages/experimental/hooks-claude-code

DSH: `packages/experimental/hooks-claude-code` (`@deepseek-ai/dsh-hooks-claude-code` v0.2.3-alpha.3).

在 harness 的拦截点上跑用户已有的 Claude Code `hooks.json` / settings `hooks` 配置：CC 方言的 stdin 载荷、
`CLAUDE_PROJECT_DIR` 环境变量、`${CLAUDE_PLUGIN_ROOT}` 展开、matcher 语义、decision 映射、超时与失败处置。
共享执行与解析在 `packages/experimental/hook-protocol`。

**Loader 行名（供 `apps/cli/plugins.go` 接线）**：`@deepseek-ai/dsh-hooks-claude-code`；
`name = "hooks-claude-code"`，`inject = ['shell', 'agents', 'workingDirectory']`。
无服务键、无 Remote 方法、无前端半边。

| DSH file | Go file |
| --- | --- |
| `src/config.ts` | `config.go` |
| `src/index.ts` | `index.go` |
| — | `package.go`（`PackageName` + `registry.Register`） |
| `tests/config.spec.ts` | `config_test.go` |
| `tests/bridge.spec.ts` | `bridge_test.go`（组合与夹具在 `harness_test.go`） |
| `tests/coverage-cases.ts` | `coverage_cases_test.go` |
| `tests/coverage-config.spec.ts` | `coverage_config_test.go` |
| `tests/coverage-stop.spec.ts` | `coverage_stop_test.go` |
| `tests/coverage-context.spec.ts` | `coverage_context_test.go` |
| `tests/coverage-edge-paths.spec.ts` | `coverage_edge_paths_test.go` |
| — | `process_posix_test.go` / `process_windows_test.go`（`kill(pid,0)` 存活性探针的按平台实现） |
| `README*`、`README.i18n.yaml`、`locale/*.json`、`package.json`、`tsconfig.json` | —（文档 / 构建与本地化元数据） |

## API

| DSH | Go |
| --- | --- |
| `name` / `inject` / `Config` / `apply` | `Name` / `Inject` / `Config` + `ConfigSchema` / `Apply`（插件形态：`Plugin.Name/Inject/ConfigSchema/Activate`） |
| `parseClaudeCodeConfig(raw, vars?)` | `ParseClaudeCodeConfig(raw any, vars SubstitutionVars) (ParsedClaudeConfig, error)` |
| `substituteCommand(command, vars)` | `SubstituteCommand(command string, vars SubstitutionVars) string` |
| `CLAUDE_EVENTS` | `ClaudeEvents` |
| `ClaudeCodeHookConfig` / `SkippedHook` / `ParsedClaudeConfig` / `SubstitutionVars` | 同名类型 |
| `CONTEXT_SOURCE = {kind:'hooks-claude-code'}` | `SourceKind = "hooks-claude-code"` |

配置 schema 与 DSH 逐键一致（`configPath` 必填、`pluginRoot` / `projectDir` 可选、`defaultTimeoutMs`
默认 600000、`stderrSummaryMaxChars` 默认 500），可选值用指针承载 DSH 的 `undefined`。
会话事件 `hook/invoked`、`hook/result` 由 `hook-protocol` 写入（`sf.NewObject`，键序同 DSH 字面量）。

拦截点接线（与 DSH 同一批内核事件）：

| DSH 事件 | Go | 映射 |
| --- | --- | --- |
| `agent/created` | `coreagent.OnCreated` | `SessionStart`（detached，await） |
| `agent/pre-step` | `coreagent.OnPreStep` | `UserPromptSubmit` → `reject` / 前置 `additionalContext` |
| `tools/pre-execute` | `tools.OnPreExecute` | `PreToolUse` → `deny`（`HookError/HOOK_DENIED`）/ `ask` |
| `tools/post-execute` | `tools.OnPostExecute` | `PostToolUse` → `block`（`HookError/HOOK_BLOCKED`）/ 附加上下文 |
| `agent/turn-stopping` | `coreagent.OnTurnStopping` | `Stop` → `agent.steer` 强制继续 |
| `subagent/start`、`subagent/end` | `scope.On(ctx, subagent.EventStart/EventEnd, …)` | `SubagentStart` / `SubagentStop`（仅观测） |

## 偏差

- **`AbortSignal` → `context.Context`；`AbortSignal.any([a,b])` → `mergeContexts(a, b)`**：Go 没有可组合的
  AbortSignal，`agent/created` 的 owner 信号由「工厂初始化 context + detached 桥信号」合并而成（只合并取消，
  不传值，与 AbortSignal 一致）。为什么 Go 只能这样：语言层没有 signal 组合原语。用户可见后果：取消仍是
  协作式的，但桥内部已把合并后的 context 传给 `workingDirectory.Ensure` 与 `RunHook`，hook 进程仍在桥被
  卸载时被杀。
- **`ctx.effect(() => () => detached.drain())` → `ctx.EffectLabeled(label, …{CleanupOf(drain)})`**：内核的
  effect body 返回同步 cleanup 列表。为什么 Go 只能这样：内核没有 Promise 化的 disposer。用户可见后果：
  fiber 卸载时会**同步**排空在途 hook（DSH 是 await），因此卸载返回即代表 hook 子进程已被杀并回收。
- **`detached.track(promise); await run` → `Track(func() error)` + settle channel**：DSH 把「已启动的
  promise」交给 tracker 后 await 同一个 promise；Go 的 `Track` 只接受一段在自身 goroutine 里跑的函数，
  所以桥先登记一个「等待本次运行结束」的闭包再同步跑运行（`close(settled)` 收尾）。为什么 Go 只能这样：
  没有可移交的在途句柄。用户可见后果：与 DSH 相同——卸载会中止并等待 SessionStart / SubagentStart /
  SubagentStop 的运行结束，SessionStart 仍然在创建完成前生效。
- **配置的原始值类型**：`ParseClaudeCodeConfig` 接受 `*sf.Object`（`sf.ParseJSON` 的 JS 形状）与 Go 的
  `map[string]any`，数字接受 `float64`/`int`/`json.Number`（对应 DSH 的 `typeof === 'number'`）。为什么 Go
  只能这样：Go 没有单一「JS 值」类型，配置入口是 Go 侧边界。用户可见后果：无——桥读文件时始终走
  `sf.ParseJSON`，只有直接调用该函数的 Go 使用者会用到宽松形式。
- **配置读/解析失败的日志文案**：DSH 用 `String(error)`（`Error: ENOENT: …` / `SyntaxError: …`），Go 用
  `%v`（`open …: no such file or directory`）。为什么 Go 只能这样：Node 与 Go 的错误渲染不同。用户可见
  后果：`hooks-claude-code: could not load hook config "…"` 前缀与「— no hooks registered」后缀逐字保留，
  中间的错误原文是 Go 的措辞；行为（不注册任何 hook、继续启动）完全一致。
- **matcher 正则用 RE2**（来自 `hook-protocol` 已记录的偏差）：后向引用 / lookaround 的 matcher 在 DSH 能
  运行，Go 在加载期判为非法并整份配置不注册（日志给 `invalid claude-code regex matcher … on event …`）。
  用户可见后果：写这类 matcher 的 hooks.json 不会静默失效，而是明确报错且不拦截；`[A-Za-z0-9_|]+` 的字面
  量语义（pipe 拆分精确匹配）逐条用例固定。
- **`stderrSummaryMaxChars` 的 NaN 只在 schema 旁路下走 DSH 文案**：Go 的配置解码走 JSON 往返，
  `encoding/json` 拒绝 NaN，所以在 schema 路径上 NaN 报的是解码错误；直接调 `Apply` 时仍是
  `hooks-claude-code: stderrSummaryMaxChars must be a positive integer`。为什么 Go 只能这样：JSON 没有 NaN
  字面量，Go 配置无法携带它。用户可见后果：真实 `hooks.json` + `cordis.patch.yml` 里不可能出现 NaN，此差异
  只存在于 JS 侧 API 的形状测试；`0` / 负数 / 小数 三条仍是 DSH 原文案。
- **`process.cwd()` 失败返回 `""`**：DSH 的 `process.cwd()` 在启动目录被删除时抛错。为什么 Go 只能这样：
  `os.Getwd()` 返回 `error`，桥不把「读不到 cwd」升级成 hook 失败。用户可见后果：极端情况下 payload 的
  `cwd` 是空串，而不是整轮失败。
- **`handlerCounter` → `atomic.Uint64`**：DSH 是模块级 `let`。为什么 Go 只能这样：注册表可在多 goroutine
  下加载多个桥实例。用户可见后果：id 前缀/递增语义不变（`claude-code:<point>:<n>`），具体数值本来就不跨
  进程稳定。
- **可选字段的「缺失」表示**：`updatedInput !== undefined` → `UpdatedInput != nil`；
  `systemMessage !== undefined` → `SystemMessage != ""`；`turn !== undefined` → `Turn *int`。为什么 Go 只能
  这样：Go 没有 `undefined`。用户可见后果：无——这些字段没有合法的空值取值，两种表示等价。
- **`ctx.on('subagent/start' | 'subagent/end')` → `scope.On(…, func([]cordis.Value))` + 类型断言**：Go 侧
  `subagent` 包只导出了 `OnProviderAdded`/`OnProviderRemoved` 两个类型化助手，start/end 用 `scope.On`
  （它会剥掉 subagent-tree 作用域载体并套用 DSH 的准入规则）。为什么 Go 只能这样：没有可复用的类型化助手，
  且不能改别人的包。用户可见后果：无——根作用域监听同样能看到全部 subagent 树。
- **`subagentChildren`（`WeakMap` 语义的 Map）→ `map[RunID]Agent` + `sync.Mutex`**：DSH 单线程无锁。为什么
  Go 只能这样：emit 监听可能在不同 goroutine 上重入。用户可见后果：无——仍是「start 留存、end 释放」，
  SubagentStop 能读到 child 已提交的 session 工作目录。
- **服务解析**：`ctx.shell` / `ctx.agents` / `ctx.workingDirectory` 在 `Apply` 里显式 `cordis.Get`，缺失时返回
  error。为什么 Go 只能这样：Go 的服务读取是 `(value, ok)`，没有 cordis 的属性访问保证。用户可见后果：
  Loader 形态下永不触发（`inject` 已要求这三个服务）；只有绕过 Loader/schema 直接 `Apply` 且组合缺服务时，
  DSH 会延迟到第一个命中 hook 运行才失败，Go 在加载期失败。
- **测试机制对应**（不是行为偏差，逐条列明以便复核）：DSH 用 `vi.spyOn(workingDirectory, 'ensure')`
  证明「没有 hook 命中时不校验目录」，Go 的 owner 是具体类型，改为在真实目录被删除后执行一次调用并断言
  成功（另加一条正对照用例证明命中 hook 时该失败会浮现）；DSH 用 `vi.spyOn(agent, 'inject')` 制造抛错，
  Go 改用 registry announcement + 会抛错的替身 agent 命中同一个「containment」分支；DSH 替换
  `ctx.shell.execute`，Go 改为组合里挂一个 Execute 必失败的 executor（服务只能 provide 一次）；
  DSH 的 `workingDirectory` 测试夹具是普通协作者对象，Go 的簇（`agent-loop-testkit` 的已记录偏差）挂真
  owner 并因此多出一条 `runtime-context` 来源的 user/message，所以断言「注入了哪些上下文」的用例按来源
  kind 过滤。

## 未移植

无。

## 未移植（非宿主行为）

- `src/index.ts` 的 `declare module` 类型增强（`MessageSourceMap['hooks-claude-code']`）：类型层，运行期不存在；
  Go 用 `SourceKind` 常量承载同一取值。
- `src/index.ts` 的 `TODO(per-session-hook-config)` / `TODO(stop-loop-guard)` / `TODO(hook-continue-false)` 注释：
  原样保留为代码注释，行为与 DSH 相同（未实现）。
- `README*`、`README.i18n.yaml`、`locale/*.json`、`package.json`、`tsconfig.json`：文档与构建/本地化元数据。
- DSH 的 `expectTypeOf` 类型断言与 `Loader.unwrapExports` 导出形状守卫：Go 用 `TestThePluginHasTheNamespaceShapeTheLoaderNeeds`
  断言 `Name`/`Inject`/`ConfigSchema`/`PackageName`（编译期已经能保证「不会塌成 default」）。