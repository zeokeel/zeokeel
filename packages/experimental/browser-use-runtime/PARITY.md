status: done

# @deepseek-ai/dsh-experimental-browser-use-runtime → `packages/experimental/browser-use-runtime`

experimental 浏览器 provider 共用的资源层：谁拥有某个 Session 的浏览器、MCP 何时激活与回收、
生命周期与错误收口。它是**纯宿主逻辑的库包**：DSH 的 `src/index.ts` 不导出 Cordis 插件，因此这里
没有 Loader 行，只有 `PackageName` 与两个入口的导出（`index.go` 的资源层、`mcp.go` 的挂载契约）。

## 文件对照

| DSH | Go | 内容 |
| --- | --- | --- |
| `src/index.ts`(211) | `index.go` | `SessionResources`（按 Agent 惰性获取、独占、串行化、取消、关闭顺序）、`OwnedSessionResource`、`SessionResourceOptions`、`available`/`get`/`run`/`dispose`、`disposed` 早关、清理失败保留所有权 |
| `src/error.ts`(38) | `error.go` | `BROWSER_SESSION_ERROR_CODES` 五个 code、`BrowserSessionError`（`HarnessError` 派生，`name`/`code` 同 DSH） |
| `src/mcp.ts`(253) | `mcp.go` | `BrowserMcpConfig` 联合 schema（launch/attach、`headless` 默认 true、endpoint 正则、`toolCallTimeoutMs`）、`validateBrowserMcpConfig`、`mountSessionMcp`、blocked 掩码与 prompt 小节 |
| `package.json` 的 `.`/`./mcp` 子路径导出 | `package.go` 的 `PackageName`、`McpImportPath` | Go 只有一个包，provider 直接 import（`mcp` 子路径在 Go 里不存在） |
| `tests/resources.spec.ts`(366) | `resources_test.go` | 资源所有权语义（见下表） |
| `tests/mcp.spec.ts`(740)、`tests/host-runtime-duplication.spec.ts`、`tests/agent-disposal.spec.ts` | `mcp_test.go` + `mcp_fixture_test.go` | MCP 挂载组合、发现、独占、拒绝、回收；假 upstream 是本测试二进制再执行（`TestMcpFixtureProcess`，对应 DSH 的 `tests/mcp-fixture.mjs`） |
| `tests/shared-host-runtimes.spec.ts` | 不适用 | 它断言 `package.json` 的 peerDependencies 声明（模块实例去重）；Go 是编译期单实例，没有第二份 `dsh-scope`/`dsh-mcp-client` |

## 已对齐的语义（逐条）

- `available`：未在销毁、未被标记 disposed、`agents.get(agent.id) === agent`、且（已持有 || 非独占 || 无其他持有）。
- `get`：惰性获取一次、并发合并到同一个 ready、调用方取消只撤回**等待**（获取仍是 Session 所有）。
- `run`：按 Session 串行（`tail` 链）、其他 Session 互不阻塞、已取消的排队操作不执行、`signal.reason.kind === 'disposed'`
  时**先**关闭浏览器再等 idle。
- `dispose`：先关每个资源（失败 → `BROWSER_CLEANUP_FAILED`，所有权保留），再跑 owner 清理；共享同一 promise。
- `mountSessionMcp`：每个存活 Session 一个 MCP 进程、`attach` 独占、工具注册进 Session 作用域、
  `mcp__<name>__*` 与 `read_mcp_resource(server=<name>)` 只属于本 Session、blocked 激活去掉 `mcp:<name>` 小节、
  prompt/工具就绪在 `agent/created`（prepend）里完成、provider 卸载先关服务器再释放 `browserUse` 注册。
- 错误码/文案：`Session is not a live browser owner`、`attached browser is already reserved by another Session`、
  `Session browser is closing`、`browser tool belongs to another Session`、`browser cleanup failed`、
  `browser endpoint must be a valid HTTP(S) or WS(S) URL without whitespace`、`<name>: browser MCP requires a working-directory provider`。

## 偏差

- **`AbortSignal` → `context.Context`，`signal.reason` → `context.Cause`。** 为什么 Go 只能这样：Go 的取消
  原因是 `error`，没有 `abort('字符串')` 这种非 Error 原因。用户可见后果：裸取消（没有显式原因）报
  `browser operation canceled`（`AbortError` 形状），有原因的取消原样透传；DSH 对非 Error 原因另包一层
  `AbortError` 的细节在 Go 里没有对象可承载。
- **融合信号的“原因”同步读取，`Done` 异步关闭。** DSH 的 `AbortSignal.any([...])` 链在同一微任务里生效；
  Go 用 `context.AfterFunc` 关闭派生 Done 会晚一步。因此 `Run` 的取消判断永远读**两个父信号**的 cause
  （`fusedWatch.cause`），而不是融合上下文的 `Cause`。用户可见后果：操作返回后的取消判定与 DSH 一致；
  只有“纯等待中点”可能晚一个调度片段，不影响结果类别。
- **`run<R>` 的返回值是 `any`。** 为什么：Go 的方法不能带自己的类型参数。用户可见后果：调用方
  （`mcp.go` 的包装器）做一次类型断言；对其他包没有 API 差异。
- **owner 清理的错误由内核记日志后继续。** DSH 的 `ctx.effect` teardown 也会把失败记下来并继续逆序清理；
  Go 内核 `DisposeAsync` 把错误返回给调用方。用户可见后果：Agent 上下文销毁时“关闭浏览器失败”会出现在
  内核日志与 `dispose` 的 `BROWSER_CLEANUP_FAILED` 里，而不是从 `agent.ctx` 销毁处抛出。
- **`createScope` 的掩码按需建立。** DSH 在 `refreshBlockedMasks` 里就地 `state.mask ??= createScope(...)`；
  Go 的 `scope.CreateScope` 需要显式 key 与错误返回，因此同一函数里加锁重试。用户可见后果：无（掩码仍是
  每激活一个、随 Agent 上下文销毁）。
- **`inject` 以 `InjectNames()` 导出。** 为什么：DSH 的 provider 各自声明 `export const inject`，Go 的
  `Inject()` 方法需要一份列表来源。用户可见后果：无（值逐字相同）。
- **未提供 `McpClientHost` 的构造隔离差异。** Go 用 `scope.Ctx.Isolate("mcpClientHost")`，与 DSH 的
  `scope.ctx.isolate('mcpClientHost')` 同名同义；没有额外偏差。

## 未移植用例（非宿主行为 / 环境与测试机制）

- `resources.spec.ts`「honors caller cancellation between shared readiness and the waiting continuation」：
  该用例依赖 Promise 微任务顺序（两个 waiter 谁先观察 readiness）。Go 没有单线程微任务队列，用 channel
  无法表达“同一步内先后”，**环境与测试机制**类；同一语义的“调用方取消不影响获取、另一 waiter 仍拿到资源”
  已由 `TestSessionResourcesCancelsOneCallerWhileAnotherRetainsTheAcquisition` 覆盖。
- `mcp.spec.ts` 中依赖 PTC 根注册表（`tool-registry-ptc`）与 scope 继承的 5 个用例
  （`keeps a blocked child's browser bindings under a PTC root`、`refuses a parent-only browser tool to a child
  under a PTC deployment root`、`holds an immediate PTC turn until the first SDK includes browser tools` 等）：
  它们断言的是 `tool-registry-ptc` + `core/scope` 的继承与掩码交互，**已由别处覆盖**（`packages/core/tools`
  与 `packages/core/scope` 的测试固定同一层语义），本包只保留纯 native 根的等价用例。
- `mcp.spec.ts` 的“创建信号在 discovery 中途取消”用例：为什么没翻译——Go 的 agent 生命周期信号不派生自
  `agents.create({signal})`，且 `mcp-client` 的启动就绪等待用的是 `context.Background()`（属
  `packages/mcp/mcp-client` 的行为，见其 PARITY）。本包用两个可达的等价用例替代：
  `TestMountRollsBackDiscoveryWhenTheProviderUnloads` 与 `TestMountRollsBackAFailedDiscovery`。
  用户可见后果：取消一个正在启动的 Session 不会立刻中断它的 MCP 握手，但 Agent 上下文销毁仍会关掉该进程。
- `shared-host-runtimes.spec.ts`：断言 npm 的 peerDependencies 声明，Go 编译期只有一个实例，**非宿主行为**。