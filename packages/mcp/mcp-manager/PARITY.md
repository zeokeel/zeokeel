status: done

# PARITY — packages/mcp/mcp-manager

DSH: `packages/mcp/mcp-manager` (`@deepseek-ai/dsh-mcp-manager` v0.2.3-alpha.3). Loader row `mcp-manager`
→ service package (`ctx.mcpManager`, `inject = ['tools']`); subpath entry
`@deepseek-ai/dsh-mcp-manager/server` → `mcp-manager-server` row.

## 文件对照

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (service, reconciliation, `List`/`Register`/`Restart`/`Probe`/`StartAuthorization`/`CancelAuthorization`/`SignOut`/`Watch`/`WhenSettled`, entry validation), `plugin.go` (plugin glue + Remote methods) |
| `src/types.ts` | `types.go` (`McpManagedServerStatus`, `McpManagedServerView`, `mcp-manager/status`) |
| `src/entry.ts` | `entry.go` (`McpManagedServerEntry`, `ServerEntrySchema`, `ParseServerEntry`) |
| `src/server-row.ts` | `plugin.go` (`ServerRowPlugin`, `RowConfigSchema`) |
| `tests/manager.spec.ts`, `tests/composition.spec.ts` | `manager_test.go`（条目校验、重复 credentialKey、挂载/列表/重启、禁用、注册与移除、未知服务器、探测、授权拒绝、watch 流、首轮等待、Remote 面、状态 JSON 形状、挂死回归两例） |
| `tests/oauth.spec.ts` | 部分覆盖：`manager_test.go` 的授权拒绝用例 + `mcp-client` 的 OAuth 端到端（真实 `authorization` 服务）；跨 OAuth 的浏览器回调在 mcp-client 侧覆盖 |
| `src/client/**` | 不移植（非宿主行为） |

## 对外服务与 Remote

- 服务：`mcpManager`（`Key`, `*McpServerManager`）。
- Remote（与 `typert.remote-client.js` 一致）：
  - `mcpManager/restart`（unary，参数 `name`，结果 void）
  - `mcpManager/probe`（unary，参数 `name`，取消参数 `signal`，结果 `McpProbeResult`）
  - `mcpManager/watch`（stream，取消参数 `signal`，每帧 `McpManagedServerView[]`）
- 事件：`mcp-manager/status(name, status)`。`OnStatus` 是本仓库的订阅面（DSH `ctx.on` + 聚合派发），
  由本包自己驱动、失败进聚合（见偏差）；内核总线上的监听器仍由 `ParallelAsync` 派发，仅作兼容保留。
- 子路径行：`@deepseek-ai/dsh-mcp-manager/server` → `ServerRowPlugin`（`inject = ['mcpManager']`，
  `serverName` + 条目字段，`enabled` 被 schema 拒绝）。

## 偏差

- **`internal/config` 写时校验（已实现，机制换成本仓库 loader 的候选检查）**：DSH 在设置写入时用
  `ctx.on('internal/config', (fiber, next) => ...)` 对候选配置做两件事——`servers.<name>` 不能占用
  另一个插件已注册的名字（原文 `servers.<name>: a plugin already registers this server name — rename
  the entry key`），以及把 `{...servers, ...registrations}` 合并后整体再校验（含 OAuth credentialKey
  重复）。逐字移植需要内核的 `internal/config` 瀑布能失败且能从宿主主动触发，而 `v0.1.3` 两样都没有：
  `ConfigHook` 只有返回值、panic 被 `ConfigNext` contain 后继续（无法否决），`waterfallConfig` 不导出，
  只有 `Fiber.Update`（会重启）会跑它。因此改用等价的仓库侧通路：`loader.Entry.OnConfigCandidate`
  注册本 entry 的候选检查（`Entry.resolveConfig` 与 `config-editor` 的写前
  `CheckConfigCandidate` 都会跑它），`McpServerManager.CheckConfigCandidate` 实现 DSH 那两件事。
  入口作用域由 loader 按 entry 保证（DSH 用 `fiber !== owner` 判断），文案、顺序（先名字冲突、后合并
  校验）与 DSH 一致。`config-editor` 原先自己做的插值+校验改为在最后调用该检查，写入被拒时 profile
  文件保持原内容。
- **序列化**：DSH 用 promise 尾链把生命周期操作串起来；这里用 `opMu` 互斥锁，语义相同
  （重协调与 `Restart` 串行、probe 不串行）。`mount` 由 `reconcileOnce`（持锁）与 `remount`
  调用，因此 `mount` 内部**不得**再取 `opMu`：实例 `Ready()` 失败时曾因此自死锁，现由
  `mount` 直接 `unmount` + `failed/load`，并有 `TestMountFailureKeepsTheManagerLockFree`
  回归（把重复加锁放回去该用例会在 `connecting` 卡到超时）。
- **装载顺序**：`servers` 字典按名字排序（Go map 无文档顺序）；DSH 保留 YAML 文档顺序。
  `McpManagedServerView` 的数组顺序因此可能与 DSH 不同（前端按键处理），字段形状一致。
- **行配置读取接受有序对象**：`@deepseek-ai/dsh-mcp-manager/server` 行的 config 从 YAML/JSON 补丁读出来是
  `*sf.Object`（有序，D12），`Activate` 用 `sf.Members` 读取，与普通 Go map 取值一致；以前只接
  `map[string]any` 会让该行悄悄注册不出服务器（组合测试 `client-ui-connectors`
  `TestBundlePatchMountsWithTheRealServices` 覆盖）。
- **`whenSettled`**：DSH 通过 `watch` 异步迭代器等待；这里用 `Watch` 返回的通道，语义相同。
- **激活后首轮协调**：DSH 在 `fiber.await()` 后排队；这里在 Activate 末尾起 goroutine 触发，
  消费者看到 `connecting` 而不是「尚未出现」。
- **挂载失败的可见性**：DSH 的 `await ctx.plugin` 以激活错误 reject；内核的 `Context.Plugin`
  对被拒激活返回 `(fiber, nil)`，因此 `mcp-client.Host.Mount` 额外把 `fiber.Error()` 当作挂载
  失败（否则管理器只会报「activated without connection status」）。修好后 `failed/load` 的
  `lastError` 就是 DSH 的那条激活错误。
- 授权相关方法（`StartAuthorization` / `CancelAuthorization` / `SignOut`）在 OAuth 未配置或没有
  `credentials` provider 时返回 DSH 的原文错误；`SignOut` 的「配置在清理期间变化」检测按名字 +
  快照比对实现。
- **`mcp-manager/status` 的监听器失败告警（`status_gateway.go`）**：DSH 的
  `void ctx.parallel(...).catch(...)` 让 `Promise.allSettled` 的失败变成一个 `AggregateError`，
  再由 `logger.error(AggregateError)` **逐成员展平**成 `errors.length` 条记录。Go 内核结构上给不出
  这条通路：`ParallelAsync` 丢弃监听器结果，`EventResult` 没有 error 通道（监听器只能 panic，
  且 panic 文本只进 slog），`cordis.Events` 也不暴露监听器枚举或回调包装（`internal/listener`
  只能替换注册、拿不到原回调，异步注册根本不经过它）。因此本包自己驱动订阅者：`OnStatus(ctx, fn)`
  是一个 ctx 作用域订阅（随 ctx 卸载撤回），`notifyStatus` 在后台 goroutine 里先 `emit`（全部并发、
  逐个 `recover`、失败按订阅顺序聚合，等价 `allSettled` + `AggregateError`），再照旧
  `ParallelAsync` 派发给内核总线上的监听器，最后写日志：一条
  `mcp-manager: a mcp-manager/status listener failed for "x"` + **每个成员一条**
  `DescribeError(member)` 记录（聚合对象本身不落日志，与 DSH 展平一致；`{errors:[...]}` 形状由
  `StatusListenerFailures.Errors()`/`Unwrap()` 提供给程序化消费者）。本仓库内的状态监听器都走
  `OnStatus`：`mcp-account` 的 `ServerAccount.Observe` 已从 `ctx.On` 改到 `McpManager.OnStatus`
  （见该包 PARITY），因此页面回调的 panic 也会成为聚合里的一个成员，而不是只进内核 slog。
  **剩余覆盖边界**：任何**新**代码若绕过 `OnStatus` 直接 `ctx.On("mcp-manager/status", …)`，
  其 panic 仍由内核 contain（内核不暴露监听器枚举，管理器无法代管）；这不是行为差异的来源，
  因为 DSH 侧同样的监听器经 `ctx.parallel` 会进聚合，故新增监听器必须用 `OnStatus`。

## 未移植

无。DSH 的 `internal/config` 写入校验已按上面的仓库侧通路实现（机制差异见偏差）。

## 测试

`CGO_ENABLED=0 go test -tags purego -count=1 -p 1 ./packages/mcp/mcp-manager` 全绿；
`-race`（`CGO_ENABLED=1`）全绿。假服务在 `fake_server_test.go`（本地 stdio 子进程，`TestMain`
拦截子进程调用）。

`TestConfigCandidateRejectsRegisteredNamesAndInvalidEntries`（写时名字冲突原文 + 无效条目 + 空候选）、
`TestConfigCandidateSeesRegisteredOAuthKeys`（合并后的 credentialKey 重复）；loader 侧
`third_party/loader/config_check_test.go`（`ResolveConfig`/volatile 提交都被拒绝、撤回与替换语义）、
`packages/boot/config-editor` 的 `TestRefusesWriteThePluginConfigCheckRejects`（写入被拒时文件不变）。

`status_gateway_test.go`（`mcp-manager/status` 网关）：`TestStatusListenerFailureIsLogged`（日志文案
+ 逐成员展平 + 订阅顺序 + 正常监听器与生命周期不受影响）、
`TestStatusListenerFailuresAggregateEveryFailure`（`Error()`/`Errors()`/`Unwrap()` 的
`{errors:[...]}` 形状、不短路、订阅顺序）、`TestStatusListenerPanicIsAContainedFailure` 与
`TestStatusListenerPanicIsAggregated`（panic 也算一个成员，且不影响其他监听器）、`TestKernelRegisteredStatusListenerStillReceivesTheEvent`（内核车道不回归）、
`TestStatusSubscriptionEndsWithItsContext`（订阅随 ctx 卸载/Disposer 撤回）。
