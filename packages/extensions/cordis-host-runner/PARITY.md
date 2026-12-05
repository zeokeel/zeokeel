status: done

# PARITY — packages/extensions/cordis-host-runner

DSH: `packages/extensions/cordis-host-runner` (`@deepseek-ai/dsh-cordis-host-runner` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-cordis-host-runner`; service `dynamicCordisRunner`; Remote namespace
`dynamicCordisRunner`; 附带服务 `cordisInspect`（`inspect-registry.ts`）。

**Status: partial.** 分包口径（HANDOFF §7 D5）：**动态 Cordis 运行器**（运行期加载/执行用户提供的
TS 插件：不可变 Package 定义、Host 半边沙箱、人工审批的 Client 激活、跨页 invoke）不移植。但该包的
**宿主面**不都属 D5 —— `inspect-registry` 是 DSH 运行器**在旁边构造**的独立服务，第一方 inspect 提供者
也只是读本构建已有的服务。因此本包按"属 D5 / 不属 D5"分开：不属 D5 的全部补齐（Client 查询跨页路由、
`resolveInspectQuery`、`Config`/`Runtime`/`Tool` 三个 Host 提供者），属 D5 的逐文件逐能力列明（下表 + §2/§5）。

## 1. 文件级对照表（`src/` 10 个文件，16990 行）

| DSH 文件 | 行 | Go 文件 | 状态 | 说明 |
| --- | ---: | --- | --- | --- |
| `src/index.ts` | 1299 | `index.go` | **部分** | 行（Config schema、`inject: ['tools']`、行名）、服务键、3 个 Remote 方法、inspect 注册表与第一方提供者的挂载。运行器本体（`define/undefine/run/stop/snapshot/reference/listPlugins/inspectPlugin/inspectPackage` 与全部激活/审批/steering 私有实现）属 D5。 |
| `src/types.ts` | 403 | `types.go` | **部分** | inspect 线词汇全部移植（provider 视图、`CordisInspectQueryRequest/Resolved/Resolution/ResolveAck`）＋ `inventory` 线与 `RunAttempt` 形状；运行/审批状态类型（`DynamicCordisRunResponse`、`ResolveAck`、`InvokeResult`、`RenderFailure`…）随 D5 不做。 |
| `src/inspect-registry.ts` | 366 | `inspect.go` | **已实现** | 服务名、目录顺序、manifest 校验、输入/输出 JSON-Schema 校验、8 个拒绝码、**整条跨页 Client 路径**（`cordis/inspect-query` 广播 → 页面经 Remote 回答 → `clientInspectTimeoutMs` 截止 → 首个失败诊断保留 → `cordis/inspect-query-resolved` → 卸载时结算）。 |
| `src/inspect-providers.ts` | 136 | `inspect_providers.go` | **部分（3/5）** | `Config`（`listConfigs`）、`Runtime`（`getVersion`）与 `Tool`（`listTools`）已移植并按 DSH 相对顺序注册；`Service`/`Event` 见 §5（数据属 D5 语境）。 |
| `src/inspect-config.ts` | 126 | `inspect_config.go` | **已实现** | 读运行中 Loader 树：目录页（`id`/`patchId`/`name`/`status`、`name` 过滤、`offset`/`limit`、`total`/`nextOffset`）、单行查询（`packageDir`、`acceptsMissing`、`limitations`、JSON Schema 2020-12 投影 + `$defs.loaderExpression`）、五种状态（`schema`/`absent`/`unsupported`/`tree`/`inactive`）。用 `app-boot` 的 `CreateConfigProjector`/`IsNativeConfigSchema`/`LoaderExpressionSchema` 与 `pluginPackages.PackageOf`，查询错误按 DSH 文案（`unknown entry id "…"` → `INSPECT_TARGET_NOT_FOUND`；畸形字段 → `INVALID_ARGS` 文案，经注册表映射为 `INSPECT_FAILED`）。测试 `inspect_config_test.go`（真实 Loader + 四类行）。 |
| `src/registry.ts` | 277 | — | **D5 不做** | 动态 Plugin/Package/Run 注册表（铸造 id、pending 审批请求、会话归属）。 |
| `src/lifecycle.ts` | 57 | — | **D5 不做** | Host 半边 fiber 起停、缺服务停泊、回收。 |
| `src/sandbox.ts` | 237 | — | **D5 不做** | `vm` 求值与源码前置检查（禁用 require/import、危险全局）。 |
| `src/guard.ts` | 912 | — | **D5 不做** | 动态插件工具/handler 守卫与 `PluginToolError`。 |
| `src/api-catalog.ts` | 13177 | — | **D5 不做（数据）** | `scripts/gen-cordis-api.ts` 从 **DSH 自己的 TS 源** AST 生成的目录（Service/Event/Type/Inherited，5 类查询）。它只服务"给动态插件写代码的模型"，且描述的是本 Go 组合里**不存在**的 TS 服务；原样服务会误述运行中的宿主。见 §5 的取舍说明。 |
| `tests/*.spec.ts`（9 个，2279 行） | 2279 | `index_test.go`、`inspect_client_test.go`、`inspect_providers_test.go`、`inspect_config_test.go` | **部分** | `inspect-registry.spec.ts`（Client 完成/拒绝分类/超时配置）、`inspect-providers.spec.ts`（目录/版本/Config/Tool/未声明方法）已逐条移植为 Go 用例；`runner.spec.ts`、`sandbox*.spec.ts`、`versioning.spec.ts`、`composition.spec.ts` 测运行器本体（D5）。 |
| `package.json`、`locale/*.json`、`README*`、`tsconfig.json` | — | — | **非宿主行为** | 行名/schema 已在 `index.go`；文案与本地化由 DSH 发布产物提供。 |

## 2. Remote 方法（12 个：3 个已实现 / 9 个 D5）

计数说明：`DynamicCordisRunnerService` 上共 12 个 `@Remote`。任务书说"10 个不做"是按"只实现
`inventory`+`syncInspectManifest`"的旧基线算的；本轮把 `resolveInspectQuery` 补进实现（它不属 D5），
所以 D5 不做的是 9 个。

已注册（`gateway.Register`）：

| Endpoint | 线上形状 | 答案 |
| --- | --- | --- |
| `dynamicCordisRunner/inventory` | 无参数 | `[]`（D5：没有运行器就没有动态 Plugin，行永不为非空） |
| `dynamicCordisRunner/syncInspectManifest` | `(providers)` | 显式 `null`；整份快照先校验再替换（拒绝时保留上一份） |
| `dynamicCordisRunner/resolveInspectQuery` | `(agentId, requestId, resolution)`，`resources: {session: agentId}` | `{accepted}`；只有"合法成功且确实结算了一个 pending 查询"才 `true` |

**D5 不做（9 个）**，以及**前端会看到什么**：这些方法全部只在"存在动态插件/发生了动态运行事件"时才会被调用，
本构建既不会产生那样的状态也不会发那些事件，因此正常使用中前端**不会调用到它们**；一旦调用，Gateway 返回
`gateway/invocation-unavailable`（`no active Remote method exports this endpoint`），前端的 `remote.*` 调用
按 DSH 的失败分支 `answered.ok === false` 处理（`cordis-client-runner` 会把它包成
`<code>: <message>` 的错误或 `.catch` 记日志；`ui-cordis` 面板的按钮只会出现在空的库存行下，永不出现）。

| Endpoint | 调用方（前端） | 属 D5 的原因 | 前端可见后果 |
| --- | --- | --- | --- |
| `runHostHalf` | `cordis-client-runner`（收到 `cordis/request-run` 后） | 需要 Host 半边沙箱与 fiber 起停 | 无事件 → 不调用 |
| `getClientCode` | 同上（Client 半边加载） | 需要不可变 Package 的源码存储 | 同上 |
| `resolveRequestRun` | 同上（审批结论回送） | 需要 pending 审批表 | 同上 |
| `settleUserRun` | 同上（面板手动运行结算） | 需要运行表 | 同上 |
| `invoke` | `cordis-client-runner` 的 `host.call()` | 需要 Host handler 表（`guard.ts`） | 同上 |
| `reportRenderFailure` | `cordis-client-runner`（Slot 渲染失败） | 需要 run 表与 steering 文案 | 同上 |
| `reportClientGuardFailure` | 同上（运行期守卫拒绝） | 同上 | 同上 |
| `stopFromPanel` | `ui-cordis`（行内"停止"） | 行只在 `inventory` 非空时渲染 | 面板无行 → 不调用 |
| `undefineFromPanel` | `ui-cordis`（行内"删除"） | 同上 | 面板无行 → 不调用 |

### 4 个 `cordis/*` 事件（D5）——逐条说明前端会看到什么

这 4 个事件**在 `packages/api/remotes` 的转发白名单里**（`APIRemoteForwardedEvents`，与 DSH
`remote-events.ts` 同名同模式），所以浏览器的 `ctx.remote.$on(...)` 订阅链本身是通的；本构建只是**从不产生**
它们（没有运行器就没有动态 Package 与运行请求）。前端页面因此看到的是"安静的初始态"，不是错误：

| 事件 | DSH 何时发出 | 前端订阅者（已内嵌发布包） | 本构建前端的可见后果 |
| --- | --- | --- | --- |
| `cordis/dynamic-package` | 运行器登记了一个动态 Plugin（定义/启用） | `ui-cordis` `client/index.ts` → `inventory.refresh()` | 永不发出 → 面板不刷新；`dynamicCordisRunner/inventory` 恒为 `[]`，面板本来就是空库存（"没有动态插件"），与刷新前的显示一致 |
| `cordis/dynamic-retract` | 动态 Plugin 被停止/删除 | `ui-cordis` → 刷新；`cordis-client-runner` `client/index.ts` → 让 `runtime` 卸载该包 | 永不发出 → 没有可卸载的包；runner 侧不启动任何东西 |
| `cordis/request-run` | 模型请求运行一个 Host 半边（进入人工审批） | `cordis-client-runner` → `orchestrator` 开启一次运行；`ui-cordis` → 展示待审批 | 永不发出 → 没有审批弹窗、没有 Client 半边加载，也没有后续 `runHostHalf`/`getClientCode` 调用 |
| `cordis/request-run-resolved` | 该次运行被结算（批准/拒绝/结束） | 两者 → 关闭 orchestrator / 刷新清单 | 永不发出 → 没有需要关闭的运行 |

补充：`cordis/inspect-query` 与 `cordis/inspect-query-resolved` 这两个事件**已实现并真实收发**
（`inspect.go` 的跨页 Client 查询路由，§3.1），与上表 4 个 D5 事件不是同一类。

## 3. 本轮新补（不属 D5 的宿主面）

1. **Client inspect 跨页路由**（`inspect.go`）：`Query("client", …)` 改为真正的路由 —— 选 provider/method、
   校验输入、无活页面则 `INSPECT_CLIENT_UNAVAILABLE` 快速失败、否则广播 `cordis/inspect-query`
   （`{requestId, agentId, provider, method, input?}`）、按 `clientInspectTimeoutMs` 设截止、页面经
   `resolveInspectQuery` 回答后按输出 schema 校验并结算、保留**首个**失败/非法答案作为超时诊断、每次结算发
   `cordis/inspect-query-resolved`、fiber 卸载时把 pending 查询结算为 `INSPECT_CLIENT_UNAVAILABLE`
   （`Client inspect registry was disposed`）。这使 `cordis_inspect {platform:"client"}` 从"永远拒绝"变成 DSH 行为。
2. **`dynamicCordisRunner/resolveInspectQuery`** Remote 方法（含 `resources.session`），`{accepted}` 语义与 DSH 一致：
   别的 Session 的回答既不接受也不计入诊断；迟到/未知请求一律 `false`。
3. **`Runtime` Host 提供者**：`getVersion` 返回内嵌 DSH 发布版本（`internal/buildinfo` + `frontend.FS`），
   这是插件 `engines.dsh` 比较的那个版本。
4. **`Tool` Host 提供者**：`listTools` 用 `ctx.tools` + `Agent` 的 Scope 列出该 Agent 能直接调用的工具
   （`tools.ProjectToolSchema(..., true)` 的脱离投影）。
5. **`inspect.go` 与服务生命周期**：`clientInspectTimeoutMs` 从此**真正驱动行为**（此前是死配置）；
   提供者按 fiber effect 注册、卸载时随行撤销；`syncInspectManifest` 改为"先校验后替换并返回错误"，
   与 DSH 的快照校验顺序一致。
6. **`Config` 提供者**（`inspect_config.go`）：DSH `inspect-config.ts` 的完整移植（目录页、单行投影、五种状态、`packageDir`、DSH 的拒绝码与文案）。`app-boot` 侧只新增一个导出 `LoaderExpressionSchema()`（`LOADER_EXPRESSION_SCHEMA` 的 `$defs` 项）。`inactive` 判据与 DSH 的 `fiber.uid === null` 同义（`liveFiber()` 判内核 `Fiber.UID()` 的 ok，disposed fiber 即为 `inactive`）。
7. **`resolution` 走 DSH 的 strict oneOf**（原 §5.3）：`CordisInspectQueryResolution.UnmarshalJSON` 在 wire
   边界执行 `lib/typert.host.js` 的 `strictCodec`——成功支必须带 `data` 且只允许 `ok`/`data`；拒绝支必须带
   `reason`（`provider-missing|method-missing|invalid-input|provider-error|cancelled`）与 `message`，且只允许
   这三个成员。失败形状即 DSH 的 `gateway/input-invalid`（`wire field "resolution" failed boundary
   validation`，`details.field = "resolution"`），不再被当成"非 cancelled"静默进诊断；handler 内的重复校验已删除（单一执行点）。
8. 测试：`inspect_client_test.go`（路由/快速失败/截止与诊断/首个合法答案胜出/输出校验保留/
   跨 Session 忽略/取消/卸载结算/Host 旁路/拒绝分类/Remote 线形状 + `resolution` 的 7 个 strict 拒绝）、
   `inspect_providers_test.go`（目录与撤销/版本/工具列表/未声明方法）、`inspect_config_test.go`
   （目录/分页/过滤/投影/拒绝/disposed fiber）。

## 4. 偏差

1. **`syncInspectManifest` 与 `resolveInspectQuery` 之外的运行器方法未注册**（§2）。不是"空实现"，而是
   Gateway 的 `gateway/invocation-unavailable`；DSH 中这些方法总是存在。理由 D5。
2. **无第一方 `Service`/`Event` 提供者**：`cordis_inspect` 的 Host 目录是 `["Config","Runtime","Tool"]`，
   DSH 是 `["Service","Event","Config","Runtime","Tool"]`；模型问这两个 provider 得到
   `INSPECT_PROVIDER_NOT_FOUND`（DSH 会有内容）。理由见 §5（数据属 D5 语境且会误述本宿主）。
3. **`ctx.effect(() => register(provider))` 的抛错分支改为"记录并跳过"**：DSH 在构造期抛错会让整行失败；
   Go 的 fiber effect 不能失败，重复 id 只会让该提供者缺席并写一条 warn 日志
   （`cordis-host-runner: inspect <id>: …`）。可观察差异仅在 Provider id 重复这种病态组合下。
4. **取消语义**：DSH 抛 `AbortError`/signal reason；Go 返回 `context.Cause(signal)`，工具侧按 ABORTED 分类，
   等价。
5. **`inventory` 恒为 `[]`**（D5）：DSH 会返回进程内动态 Plugin 行。前端 `ui-cordis` 面板因此永远无行。
6. **Config 字段保留**：`vmTimeoutMs` 仍不驱动任何行为（D5：没有 VM）；`clientInspectTimeoutMs` 已生效。

## 5. 剩余项（按产品决定不做）

1. **`Service`/`Event` 提供者**（`api-catalog.ts`）。技术上可移植（数据文件 + 5 个查询函数），但：
   ① 它是"给动态插件作者看的 DSH **TS** API 目录"，D5 之后没有消费者；
   ② 其内容描述 DSH 的 TS 服务，与本 Go 组合的实际服务/事件不一致，原样提供会误导模型。
   若将来恢复动态 Cordis，需连同生成器（`scripts/gen-cordis-api.ts` 的 AST 走查）一起移植，而不是搬数据。
   这是 D5 的必然结果：能力被有意移出范围，不是本移植的缺口。

`Config` 提供者与 `resolution` 的 strict oneOf 校验原列在本节，**已在本轮补齐**（§3.6/§3.7，含
"disposed fiber 判 inactive"与 strict codec 的成员/必需键两处补强）。

## 6. 内核请求

无。本轮补的内容全部落在既有内核能力内（`ctx.Emit` 的结构体载荷、`ctx.Effect` 的卸载、Gateway 的
`HasLiveClient`/`WithResources`），`docs/KERNEL-REQUESTS.md` 不需要新增条目。

## 7. 不移植（非宿主行为）

`src/client/**` 属 DSH 前端产物（本仓库直接内嵌发布包）；`locale/*.json`、`README*`、`tsconfig.json`
由发布产物提供。`src/sandbox.ts` 的 vm 语义、`src/guard.ts` 的守卫、`src/registry.ts`、`src/lifecycle.ts`
属 D5（见 §1、§2）。