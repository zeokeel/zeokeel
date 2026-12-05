status: done

# @deepseek-ai/dsh-experimental-browser-use-stagehand-native → `packages/experimental/browser-use-stagehand-native`

DSH：`packages/experimental/browser-use-stagehand-native`（v0.2.3-alpha.3，`src/` 738 行 / `tests/` 约 58 个 it）。
Loader 行名 `@deepseek-ai/dsh-experimental-browser-use-stagehand-native` → `Plugin{}`；插件 `Name()`
`experimental-browser-use-stagehand-native`；`Inject()` 与 DSH 逐字一致
（`browserUse`、`agents`、`tools`、`systemPrompt`）；独占注册名 `stagehand-native`；工具名
`stagehand_{navigate,tabs,screenshot,act,observe,extract}`；提示词节 `browser-use:stagehand-native`
（order = `TOOL_COMPUTER_USE`，退休文案 `The instructions for browser-use:stagehand-native no longer apply.`）。

**替换方案（基础能力替换路线）**：DSH 每个存活 Session 起一个 `node:worker_threads` Worker，在 Worker 里让
pinned `@browserbasehq/stagehand` 4.4.0 接管 CDP 连接，act/observe/extract 由 Stagehand 的浏览器扩展
自带模型推理完成。ZeoKeel 不随包附带 Node（D9）、零 cgo（D24），所以**宿主逻辑照 DSH 移植，底座换成
`internal/browsermcp`（CDP 客户端）**，act/observe/extract 的推理循环改由本地 `llm` 服务承担（`infer.go`）。
每 Session 的 "worker" 变成**进程内驱动实例**：所有权、独占、取消、回收顺序、失败分类与错误码全部照 DSH。

## 文件对照

| DSH | Go | 内容 |
| --- | --- | --- |
| `src/index.ts`（222） | `index.go` | `Name`、`Inject`、`Config`(=resolved `NativeBrowserConfig`)、`ConfigSchema`（schemastery 逐字段同 DSH）、`ParseConfig`、`ValidateConnectionConfig`（四条 `apply` 检查 + endpoint 正则）、`Apply`（保预留 → 资源层 → 工具/提示词/`tools/execute` 包装）、`browserProvider.open`（launch→Chromium、connect→worker、清理聚合）、`nativeHandle`（惰性连接/取消后重连）、`mountTools`、`methodDescriptions`、`inputSchemas`、`Guidance` |
| `src/error.ts`（61） | `error.go` | `Codes`（`STAGEHAND_ERROR_CODES` 五条，顺序同 DSH）、`IsStagehandErrorCode`、`StagehandError`（name 同 DSH）、`StagehandDrainError`（name `StagehandDrainError`、code `STAGEHAND_CLEANUP_FAILED`） |
| `src/native.ts`（168） | `native.go` | `StagehandModelConfig`、`StagehandModelSchema`/`ParseStagehandModel`（非空 apiKey 文案逐字、strict 未知键、`provider/model` 前缀）、`NativeBrowserConfig`、`BrowserMethod`/`BrowserMethods`、`ParseBrowserArguments`（zod 同形错误的 `arguments.<field>: <message>` 形状）、`OpenNativeBrowser`、`nativeRuntime.Execute` 的六个分支与 `selectPage`/`resolvePage`/`listPages`（DSH pageId `tab-N` 语义）、`textResult` |
| `src/launch.ts`（64） | `launch.go` | `OwnedChromium`、`launchChromium`（scrubbed 子环境、独立 profile、`operationTimeoutMs` 就绪预算、取消即停进程）、`browserProcess` 启动 seam |
| `src/worker.ts`（39） | `worker.go` | `WorkerData` + `ParseWorkerData`（DSH `workerData` 的 zod 形状）、`WorkerProcess`（`ready`/`close` 控制帧、初始化失败经 `ready` 观测、帧解析失败 → 诊断 + 退出码 1） |
| `src/worker-rpc.ts`（94） | `worker_rpc.go` | 帧形状保留：请求 `{method, args, reply}`、应答 `{ok:true,value}` / `{ok:false,error,name?,code?}`；`Request`（严格应答校验、取消、对端关闭）、`Answer`（严格请求校验、StagehandError 名/码透传） |
| `src/worker-client.ts`（90） | `worker_client.go` | `workerFactory` seam、`OpenBrowserWorker`（`ready` 等待、初始化取消终止、退出即失败）、`BrowserWorkerRuntime`（`Execute`/`Close`、`shutdownGraceMs` 有界 drain、`StagehandDrainError`、终止失败覆盖 drain 失败） |
| —（DSH 在 Stagehand 内） | `infer.go` | act/observe/extract 的推理循环：快照 → 本地 `llm` 工具调用循环（`snapshot`/`click`/`type_text`/`navigate`/`done`）、extract 的 JSON Schema 校验与重试、observe 的候选动作解析 |
| `package.json` | `package.go` | `PackageName` + `registry.Register(行名, Plugin{})` |
| `tests/provider.spec.ts`（445） | `provider_test.go` | 六个工具与 `type: object` 参数、惰性/每 Session 各一个浏览器、attach 独占（`BROWSER_LOCKED`）、越权参数 `INVALID_ARGS`、`arguments.url: Invalid URL` 文案、`null` 参数当 `{}`、`TAB_NOT_FOUND`、`ACT_FAILED`、独立模型路由、卸载后工具消失且预留释放、取消后重连、排队取消不下发、初始化失败回滚+重试、配置 schema 与四条连接检查 |
| `tests/worker-rpc.spec.ts`（165） | `worker_rpc_test.go` | 往返、非 Stagehand 失败 → `OPERATION_FAILED`、名/码重建、未知身份降级、畸形应答、对端关闭、取消（含无原因）、已取消不下发、畸形请求 envelope |
| `tests/worker-client.spec.ts`（176） | `worker_client_test.go` | ready→tabs→close 顺序、初始化失败保留原因并终止、初始化期取消终止、崩溃（`Worker exited (23)`）后活动与后续调用失败、drain 超时 → `CLEANUP_FAILED`、终止失败覆盖 drain、workerData 校验 |
| `tests/worker.spec.ts`（60） | `native_test.go` + `worker_rpc_test.go` | 参数分发、非对象参数、未知方法、tab 不存在 |
| `tests/native.spec.ts`（49） | `native_test.go` | 截图 text+image 结果、页操作与结果形状 |
| `tests/launch.spec.ts`（116）、`launch-process.spec.ts`（15） | `launch_test.go` | scrubbed 环境（凭证/DSH 身份变量不外泄）、独立 profile、取消停进程、启动失败不留进程、已取消不启动 |
| `tests/loader-composition.spec.ts`（132） | `composition_test.go` | 真实 AgentLoop + 脚本化双模型：首个请求带 guidance 与工具 schema、act/observe 走独立模型、工具结果进会话、截图成为持久附件、第二请求只带 `attachment` 引用不含 base64、附件字节等于截图、guidance 是固定提示词节 |
| `tests/native.e2e.ts`（257） | `e2e_test.go` | 真浏览器旅程（`ZEOKEEL_CHROMIUM` 门控）：launch → navigate → tabs → screenshot → act；本机无 Chromium 时 skip |
| `tests/fixtures/*` | `fake_cdp_test.go`、`scripted_test.go`、`fakePeer`（`worker_client_test.go`）、`fakeLauncher`（`launch_test.go`） | 假 CDP 浏览器（`internal/browsermcp` 自己的假 CDP 是包内私有）、脚本化模型、Worker 替身、启动替身 |

## 偏差

1. **worker 从 Node 线程变成进程内驱动实例（最大的可观察差异）。** 为什么 Go 只能这样：Go 没有第二套 JS 运行时，
   Stagehand 的 `worker_threads` + 结构化克隆边界无法复现（D9/D24）。用户可见后果：不存在"子进程崩溃"与
   "跨线程克隆失败"两类故障——`structured clone` 失败路径（DSH 的 `request` 对不可传输参数/结果报
   `STAGEHAND_WORKER_FAILED`）在 Go 里没有对应物，因为帧是内存值；`Worker exited (N)` 只在帧协议被破坏
   （诊断 `Stagehand Worker protocol failed:` + 退出码 1）或驱动被终止时出现。**协议帧形状保留**
   （`worker_rpc.go` 的请求/应答字段与严格校验逐条对应 DSH），保留它是为了让"畸形帧/畸形应答/对端关闭/
   取消"这些 DSH 断言的可观察行为与错误码完全一致。
2. **act / observe / extract 的推理循环由本仓库实现，不再由 Stagehand 扩展承担。** 为什么 Go 只能这样：
   Stagehand 是 JS SDK + 浏览器扩展，无法在零 cgo 的 Go 宿主内运行。用户可见后果：
   - 模型调用走**本机配置的 `llm` provider**：`model.modelName` 必须是 `provider/model`（DSH 用的是 Stagehand
     自有目录里的名字，如 `openai/gpt-5.4-mini`），因此 DSH 会拒绝的名字在这里可能被接受，反之亦然；
     该 provider 的路由/凭据由宿主 `llm` 服务决定，**不读** `model.apiKey`/`model.headers`（字段仍必填并逐字校验，
     但不会被发送）；没有挂载 `llm` 时三类工具报 `STAGEHAND_OPERATION_FAILED`（"inference is unavailable"）。
   - **提示词与上游 Stagehand 不同**：`infer.go` 的 action/extract/observe 系统提示是本仓库自己的。
   - **DOM 定位是快照近似**：元素用 CDP 可访问性快照的 `uid` 寻址（`internal/browsermcp` 的 AX 树文本），
     不是 Stagehand 的 DOM 打分器；`click`/`type_text` 的命中精度取决于该快照。
   - act 的循环上限 8 步、extract/observe 解析重试 3 次；超过即 `STAGEHAND_ACT_FAILED`（act）或
     `STAGEHAND_OPERATION_FAILED`（observe/extract），DSH 的上限由 Stagehand 决定。
   - `observe`/`extract` 的结果形状是本仓库自定（`{"data": …}`，observe 的元素为
     `{"description","method","arguments"}`），上游的附加元数据（selector 等）不存在。
3. **模型目录校验缺失。** 为什么 Go 只能这样：Stagehand 的 `StagehandClientCreateConfigSchema` 随 npm 包发布，
   不随包附带。用户可见后果：`model.modelName` 只校验"非空 + `provider/model` 形状"，占位符
   （DSH 拒绝的 `openai/gpt-5.4-mini` 之外的目录名、以及我们额外拒绝的无前缀名）行为不同；不可用的 provider
   在首次自然语言调用时报 `llm` 的 `NO_ADAPTER` 文案（包在 `STAGEHAND_OPERATION_FAILED` 里）。
4. **`AbortSignal` → `context.Context`。** 为什么 Go 只能这样：Go 的取消是协作式、派生上下文的传播要经过
   goroutine，DSH 的 `AbortSignal` 是同步的。用户可见后果：取消一个**正在推理**的调用时，推理本身不会被打断
   （与 DSH 相同——"native inference has no abort signal"），客户端立刻关闭连接并在 `shutdownGraceMs` 内等待
   drain；"取消后连接被关闭、下一次调用重连到同一浏览器"由调用方的**同步**取消原因判定（`index.go` 的
   `tools/execute` 包装），避免 Go 派生上下文传播延迟造成的抖动。
5. **Chromium 的 argv 由 `internal/browsermcp` 决定。** 为什么 Go 只能这样：Go 侧只有一个浏览器启动器，
   `internal/browsermcp` 的 PARITY 已记录它与上游 `chrome-devtools-mcp` 的 argv 差异。用户可见后果：
   `--headless=new`、`--remote-debugging-port=0`、`--remote-allow-origins=*`、独立 `--user-data-dir`、
   `about:blank` 与 DSH 一致；DSH 额外传的 `--enable-unsafe-extension-debugging` 不传（没有 Stagehand 扩展
   需要它），另外多出 `--disable-extensions` 一类净网参数；启动等待用 `DevToolsActivePort` 文件而不是解析
   stderr 的 `DevTools listening on …` 行（DSH 的 endpoint 是那条行里的 ws URL，Go 用等价 HTTP endpoint +
   `/json/version` 解析）。
6. **清理顺序：并行 → 串行，聚合错误同形。** 为什么 Go 只能这样：`Promise.allSettled` 的"两个都尝试、再判定"
   在 Go 里是顺序两次调用并各自留错，等价语义手工保留。用户可见后果：先关连接再关 Chromium；两者都失败时报
   `Stagehand browser cleanup failed`（`BROWSER_CLEANUP_FAILED`，所有权保留）；"drain 失败但自有 Chromium
   已停"这一条被忽略的规则逐字保留（attach 模式仍保留所有权）。
7. **工具与提示词注册在 provider 自己的 fiber 里。** 为什么 Go 只能这样：DSH 用子 fiber
   `browser-use-stagehand-native-tools` 承载工具，Go 的 `ctx.Plugin` 是惰性激活，注册顺序改用 effect 逆序表达。
   用户可见后果：卸载顺序相同（工具/提示词 → 浏览器会话 → `browserUse` 预留），但"卸载时工具已消失、预留仍在"
   的中间态观察不到子 fiber 状态；`Provider.Config` 归一后仍由 `Activate` 重新校验（DSH 的 `Config(input)`）。
8. **卸载失败仍然释放预留。** 为什么 Go 只能这样：内核卸载会执行全部 effect，一个 effect 失败不会中断其余
   （与 `computer-use-cua-driver-native` 同一偏差）。用户可见后果：清理失败时 DSH 保留 `browserUse` 预留
   （必须重启才能换 provider），这里报错但槽位已释放，可以重新挂载。
9. **`headers` 与 `apiKey` 的语义。** 为什么 Go 只能这样：本地 `llm` provider 自己管理凭据与请求头。
   用户可见后果：两个字段保留为必填/可选并逐字校验（空 apiKey 报 `Stagehand requires a nonblank model API key`），
   但不会随推理发送，配置里放真 key 不会生效（也不会泄露到任何地方）；`headers` 只做类型校验。

## 未移植（非宿主行为）

- `src/client/**`、`*.tsx`、`tsdown.config.ts`、`locale/*.json`、`README*.md`：浏览器半边与构建产物，按
  CONVENTIONS §3 不移植（前端用 DSH 发布产物）。
- `tests/built-attachment.e2e.ts` 与 `tests/fixtures/{built-attachment,attachment-worker}.mjs`：DSH 的
  "已构建 npm 产物 + 真实 Worker 线程" 冒烟，属构建/JS 运行时机件；等价旅程由 `worker_client_test.go`
  （真 `WorkerPeer` seam）与 `composition_test.go`（真实 AgentLoop）覆盖。
- `type` 层断言（`BrowserMethod`、`ModelConfig['modelName']` 等 TS 类型引用）在 Go 里是编译期类型，无运行期行为。