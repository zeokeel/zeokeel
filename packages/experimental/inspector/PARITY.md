status: done

# @deepseek-ai/dsh-experimental-inspector → Go 宿主 + Worker（浏览器半边不移植）

DSH 包：实验性「跨 realm CDP hub」。Host 插件（`inject: webServer, connection`）启动一个 Inspector Worker：Worker 在
回环地址上开 HTTP discovery + DevTools CDP WebSocket + Client ingest WebSocket，内部持有 source registry、Cordis
树存储、Network store、realm 注册表与全部 CDP 域适配器；Host 侧发布自己的 Cordis 拓扑、抓取出站 fetch、回答非 CDP
查询，并把浏览器 bootstrap 注入首屏、把 DevTools 路由挂在 webServer 上。

**不移植** `src/client/**`（.tsx/.css 浏览器代码）：它随 DSH 前端发布产物原样加载，Go 只移植宿主与 Worker。
本包无 Remote 方法（DSH 也没有 `@Remote`）；对外面是 Loader 行 + `inspector` Cordis 服务 + 两条 HTTP 路由 + 一条
WebSocket upgrade + Worker 自己的回环端点。

## 文件映射

| DSH | Go | 状态 |
| --- | --- | --- |
| `src/index.ts` | `index.go`（`Plugin`/`Apply`/DevTools 路由）、`config.go`（`Config`+`ConfigSchema`） | 已移植 |
| `src/host/plugin.ts` | `index.go`（`Apply`：bootstrap 路由 → 启动 Worker → 服务/注入/路由/upgrade → 清理） | 已移植 |
| `src/host/bridge/controller.ts` | `host_controller.go`（`StartInspector`/`InspectorHandle.Close`）、`config.go`（`ResolveInspectorOptions`） | 已移植 |
| `src/host/bridge/transport.ts` | `host_transport.go`（`HostInspectorSource`） | 已移植 |
| `src/host/bridge/publisher.ts` | `host_publisher.go`（`HostBridgePublisher`） | 已移植 |
| `src/host/bridge/rpc.ts` | `host_rpc.go`（`HostBridgeRPC`） | 已移植 |
| `src/host/bridge/dispatcher.ts` | `host_dispatcher.go` | 已移植 |
| `src/host/bridge/lifecycle.ts` | `host_lifecycle.go`（`WorkerLifecycle`） | 已移植（进程内，见偏差 1） |
| `src/host/inspection/network.ts` | `host_network.go`（`InstallFetchObserver` + `FetchTopics`） | 已移植（偏差 2、3） |
| `src/host/inspection/realm.ts` | `host_transport.go`（`CreateHostRealmSource`） | 已移植 |
| `src/host/inspection/cordis.ts` | `cordis_publish.go`（`PublishCordisTree`） | 已移植 |
| `src/host/cdp/{index,errors,objects,properties,runtime,console,sources,debugger,profiler,heap-profiler,stack}.ts` | `host_dispatcher.go`（Host 源不接受任何 Client bridge 命令；Host 能力表为空，同 DSH `bridgeCapabilities('',false)`） | 已移植（语义等价，未逐文件拆分） |
| `src/shared/{index,identity,service,web,dispose,json,validation}.ts` | `service.go`、`identity.go`、`web.go`、`dispose.go`、`json.go`、`validation.go`、`strings.go`、`clock.go`、`uuid.go` | 已移植 |
| `src/shared/bridge/{version,ids,publisher,buffer,rpc,control-codec,query-reader}.ts` | `control.go`、`observation.go`、`buffer.go`、`query.go`、`publisher.go`、`port.go` | 已移植 |
| `src/shared/bridge/messages/{control,observation,network}.ts` | `control.go`、`observation.go`、`host_network.go` | 已移植（Client 能力载荷现在逐字段解码） |
| `src/shared/bridge/messages/runtime/{commands,frames,command-codec,console-frames,value-codec,index}.ts` | `bridge_messages_runtime.go`（命令/结果/异常/RemoteObject/Console 帧的编解码与校验） | 已移植 |
| `src/shared/bridge/messages/sources/{commands,frames,codec,index}.ts` | `bridge_messages_sources.go`（脚本目录命令/结果、分块 base64 校验） | 已移植 |
| `src/shared/bridge/messages/query/{commands,frames,codec,index}.ts` | `query.go` | 已移植 |
| `src/shared/cdp/{capabilities,console,debugger,errors,ids,operations,property,remote-object,sources,realm}.ts` | `realm_values.go`、`inspection_realm.go`、`cdp_domains_*.go`（值模型、后端接口、能力声明与 CDP 投影） | 已移植 |
| `src/shared/cordis/{model,reader,snapshot,collector,publisher,observer,projector,object-reference}.ts` | `cordis_model.go`、`cordis_snapshot.go`、`cordis_collector.go`、`cordis_publish.go`、`cordis_store.go` | 已移植（偏差 4） |
| `src/shared/cordis/object-registry.ts` | `cordis_collector.go`（保留/解析/关闭）+ `object_registry.go`（`RealmObjectExpression`、`IdentifyRealmObjectFunction`） | 已移植（识别函数在 JS realm 内执行，见 C 类） |
| `src/shared/network/{observation,event-source}.ts` | `network_event_source.go`（增量 SSE 解析）、`inspection_network_store.go`（头部/体载荷校验） | 已移植 |
| `src/worker/server.ts`、`src/worker/entry.ts` | `worker.go`（`StartInspectorWorker`/`WorkerRuntime`，boot 校验复用 `control.go`） | 已移植（偏差 1） |
| `src/worker/bridge/endpoint.ts` | `endpoint.go`（`/json`、`/json/list`、`/json/version`、`/devtools/page/<id>`、`/ingest` 全双工） | 已移植 |
| `src/worker/bridge/hub.ts` | `hub.go`（source 打开/替换/追加/确认/重快照/拒绝/disconnect + Client 扩展帧事件） | 已移植 |
| `src/worker/bridge/runtime-rpc.ts` | `bridge_runtime_rpc.go`（`ClientRuntimeRouter`：上下文注册、请求关联、超时、Console 订阅、关闭清理） | 已移植 |
| `src/worker/bridge/source-rpc.ts` | `bridge_source_rpc.go`（`ClientSourceRouter`：分块读、关联校验、超时） | 已移植 |
| `src/worker/bridge/session.ts` | `bridge_session.go`（`SendClientSessionClosed`） | 已移植 |
| `src/worker/cdp/{protocol,target,ids,realm-sessions}.ts` | `cdp_protocol.go`、`cdp_target.go`、`realm_store.go`（`CdpStringID`/`CdpNumericID`）、`cdp_realm_sessions.go` | 已移植 |
| `src/worker/cdp/session.ts` | `cdp_session.go`（DOM → Runtime → Debugger → native → Network → DSHInspector → scaffold 的 DSH 路由顺序） | 已移植 |
| `src/worker/cdp/domains/runtime/{cdp-params,object-table,session,index}.ts` | `cdp_domains_runtime.go`（参数校验、对象表、跨 realm 路由、执行上下文事件） | 已移植 |
| `src/worker/cdp/domains/dom/{model,session,index}.ts` | `cdp_domains_dom.go`（语义文档投影、增量 mutation、NodeId/搜索/RemoteObject 映射） | 已移植 |
| `src/worker/cdp/domains/network/session.ts` | `cdp_domains_network.go`（`Network.*` 投影：requestWillBeSent/responseReceived/dataReceived/loadingFinished/loadingFailed/eventSourceMessageReceived/getResponseBody/getRequestPostData/streamResourceContent） | 已移植 |
| `src/worker/cdp/domains/debugger/{cdp-params,projector,script-registry,session}.ts` | `cdp_domains_debugger.go`（脚本注册表、scriptParsed/paused/resumed/breakpointResolved 投影、source 读取、searchInContent、evaluateOnCallFrame、native 回退） | 已移植 |
| `src/worker/cdp/domains/native.ts` | `cdp_domains_native.go`（Runtime/Profiler/HeapProfiler/Schema 的显式 native 通道） | 已移植 |
| `src/worker/inspection/realm.ts` | `inspection_realm.go`（realm/会话模型与能力声明） | 已移植 |
| `src/worker/inspection/realm-store.ts` | `realm_store.go`（`InspectorRealmRegistry`：Host + Client realm 生效顺序、上下文解析） | 已移植 |
| `src/worker/inspection/network-store.ts` | `inspection_network_store.go`（`NetworkStore`：保留策略、体捕获、SSE 事件、淘汰） | 已移植 |
| `src/worker/inspection/{query-router,cordis-query}.ts` | `inspection_query_router.go`（peer 准入/撤销/并发上限/帧上限） | 已移植 |
| `src/worker/inspection/cordis-store.ts` | `cordis_store.go`（含 `Tree()`/`ResolveObject*` 的对象路由） | 已移植 |
| `src/worker/realms/client/{index,bridge,runtime,console,sources,scripts,values,debugger}.ts` | `realm_client.go`（`ClientInspectorRealm` + Runtime/Console/Source 后端 + 脚本身份映射 + 值转换） | 已移植 |
| `src/worker/realms/host/**` | `realm_host.go`（能力形状照抄，V8 后端不支持） | 见 C 类 1 |
| `src/client/**` | — | 按设计不移植（浏览器半边随 DSH 前端原样加载） |

Go-only 文件（无 DSH 对应）：`port.go`（`MessageChannel`/`MessagePort` 的 Go 版）、`host_proxy.go`（DevTools upgrade 隧道）、
`clock.go`（`performance.now`/`timeOrigin`）、`uuid.go`（`randomUUID`/base64url）。

## 对外面（Go API / 服务键 / 端点）

- Loader 行：`experimental-inspector`（`registry.Register(PackageName, ...)`），`inject: ["webServer","connection"]`。
- 配置：`Config` + `ConfigSchema`，字段与默认值逐字同 DSH（`port` 9230、`captureFetch` true、23 个限额字段）。
- 服务：`inspector.ServiceName = "inspector"`、`inspector.ServiceKey`；`Service.Publish(topic,payload)`、
  `Service.PublishAt(...,monotonicMs)`、`Service.Cordis()`、`Service.GetTree()`。
- HTTP：`GET /api/experimental-inspector/bootstrap`（connection fetch 路由，owner-only，返回 `InspectorClientBootstrap`；
  Worker 未就绪时 503）；`/inspector/devtools`（prefix，owner-only，GET/HEAD，目录重定向 302）。
- WebSocket upgrade：`/inspector/devtools/cdp`（owner-only，隧道到 Worker CDP，保留 `clientSourceId`）。
- Worker 回环端点（127.0.0.1，端口从配置 `port` 起递增到可用端口）：`GET /json`、`/json/list`、`/json/version`、
  `ws://…/devtools/page/<targetId>`（CDP）、`ws://…/ingest`（Client ingest：clientToken 子协议 + Origin 白名单，
  帧上限 = `maxSourceFrameBytes`，query peer 优先、其后进 source registry）。
- 首屏注入：`globalThis.__DSH_INSPECTOR__ = <bootstrap>`（`webserver/index-inject`，`kind: global`）。
- 观测主题：`cordis/tree`、`fetch/start`、`fetch/request-body-chunk`、`fetch/request-body-end`、`fetch/response`、
  `fetch/response-body-chunk`、`fetch/end`、`fetch/error`。
- Client 线协议：`source/open|accepted|replace|append|append-acknowledged|resnapshot|close|rejected`、
  `client-runtime/{request,cancel,response,response-acknowledged,session-closed}`、
  `client-console/{enable,disable,event}`、`client-sources/{request,response,session-closed}`、`query/{request,response}`。
- CDP 方法：
  - scaffold：`Page.*`（enable/disable/setLifecycleEventsEnabled/getFrameTree/getResourceTree/getNavigationHistory）、
    `Target.setDiscoverTargets/setAutoAttach/getTargetInfo`、`Log.enable/disable`、`Browser.getVersion`；
  - 诊断：`DSHInspector.enable/disable/getSources/getCordisTree`（+`DSHInspector.sourcesChanged` 事件）；
  - Runtime（Client realm）：`enable/disable/evaluate/getProperties/callFunctionOn/awaitPromise/releaseObject/
    releaseObjectGroup/globalLexicalScopeNames/discardConsoleEntries` + `consoleAPICalled`/`exceptionThrown`/
    `executionContextCreated`/`executionContextDestroyed`；
  - DOM：`enable/disable/getDocument/requestChildNodes/describeNode/getAttributes/getOuterHTML/
    pushNodesByBackendIdsToFrontend/resolveNode/requestNode/performSearch/getSearchResults/discardSearchResults/
    setInspectedNode` + `documentUpdated/setChildNodes/childNodeInserted/childNodeRemoved/childNodeCountUpdated/
    attributeModified/attributeRemoved`；只读命令（setAttributeValue 等）与 `getBoxModel`/`getNodeForLocation` 显式报错；
  - Network：`enable/disable/getResponseBody/getRequestPostData/streamResourceContent/setCacheDisabled/
    setBypassServiceWorker/setExtraHTTPHeaders/clearBrowserCache/clearBrowserCookies` + `requestWillBeSent/
    responseReceived/dataReceived/loadingFinished/loadingFailed/eventSourceMessageReceived`；
  - Debugger：`enable/disable/getScriptSource/searchInContent/pause/resume/evaluateOnCallFrame` + `scriptParsed/
    paused/resumed/breakpointResolved`；其余方法走 native 回退（见 C 类 2）；
  - `Console.enable/disable`。
  其余未列出的方法：属于 native 域（Runtime/Profiler/HeapProfiler/Schema）时返回 native 不可用原因，否则
  `Method not found: <method>`（-32601）。

## 未移植（A 类）

无。

## 不可移植（C 类：Go 单二进制里不成立，每条写用户可见后果）

1. **Host realm 的 V8 后端**（`src/worker/realms/host/**`）：DSH 在 Worker 线程里用 `node:inspector` 为每个 DevTools
   连接开一个 V8 会话，Host realm 的 Runtime/Console/Sources/Debugger/nativeDomains 全部由它提供。Go 宿主没有 JS
   引擎，因此 Host realm 声明这五项为 `unsupported`（`realm_host.go`），错误文案是
   `inspector CDP: the <Domain> domain is not available in this build`。用户可见后果：DevTools 里 Host realm 的
   Console 面板为空、不能在 Host 上 `Runtime.evaluate`、Host 的 `Debugger.getScriptSource` 等无法使用；Host 的
   Cordis 结构（DOM 面板）与出站 fetch（Network 面板）仍然完整可用。Client realm（浏览器）不受影响：Runtime/Console/
   Sources 全量走 Client ingest。
2. **Host 的 native CDP 回退**（`domains/native.ts` 的 Runtime/Profiler/HeapProfiler/Schema 通道）：同上没有 V8，
   `Profiler.*`、`HeapProfiler.*`、`Schema.*` 与未知的 `Runtime.*` 方法返回
   `inspector CDP: the Host native CDP transport is not available in this build`（-32000）。后果：DevTools 的
   Performance/Profiles/Schema 面板在 Host 目标上不可用，浏览器 Client 目标的性能面板也不可用（Client 不提供 native 通道）。
3. **`identifyRealmObject` / `IDENTIFY_REALM_OBJECT_FUNCTION` 在 JS realm 内执行**：识别函数与 `realmObjectExpression`
   已逐字移植（`object_registry.go`），但只能在被测 realm 的 JS 里跑；Host 无 V8，因此 Host 侧不会产生对象识别结果。
   后果：Host 的 Cordis 节点在 DOM 面板仍可见、可展开（数据来自快照），但 Host 节点的 “Reveal in Console” 无法解析成
   Console 对象；浏览器 Client 节点的该功能正常。
4. **DevTools 前端资源不随二进制分发**：`/inspector/devtools` 路由、鉴权、302 与 404 语义与 DSH 相同，但 asset 根默认
   从可执行文件旁的 `node_modules/@deepseek-ai/dsh-experimental-inspector/lib/devtools` 解析，可用
   `ZEOKEEL_INSPECTOR_DEVTOOLS` 覆盖；都没有时 404。`--inspect` 不自动打开浏览器（桌面壳的职责）。
   后果：`dsh inspector: devtools://…` 那行照常打印，用 Chrome 打开该 devtools:// URL 即可（DSH 的推荐用法）。

## 未移植（非宿主行为）

- `src/client/**`（.tsx/.css 浏览器代码）与 `*.spec.ts` 的浏览器用例：按 CONVENTIONS §3.5 不移植，随 DSH 发布产物原样加载。
- 构建脚本（`tsdown.config.ts`、`package.json` 脚本）与 `locale/`：由 `tools/dshfrontend` 收集已发布产物。

## 偏差（每条：为什么 Go 只能这样 + 用户可见后果）

1. **Worker 在进程内**（`worker_threads`→`MessageChannel` 的 Go 版 `port.go` + `worker.go`）。Go 没有 worker thread 与
   structured clone 端口；同进程内的两条队列保序、post 不阻塞、close 只送达一次，boot 配置仍走 `ParseWorkerConfig` 校验。
   后果：`ERR_FEATURE_UNAVAILABLE_ON_PLATFORM` 分支不可能出现；`startupTimeoutMs` 不会真的超时；Worker 无法"崩溃"，
   因此 `lifecycle.ts` 的意外退出上报没有对象。
2. **`captureFetch` 包装进程默认 HTTP transport**（`http.DefaultTransport`）而非 `globalThis.fetch`。Go 没有全局 fetch；
   `packages/util/http-proxy` 已把 `http.DefaultTransport` 定义为 undici 全局 dispatcher 的对应物，沿用它。
   后果：只有走默认 transport 的出站请求被观测（显式自带 `RoundTripper` 的客户端不经过）。
3. **响应体按调用方实际读取量捕获**。DSH 克隆 response 流并发读完；Go 的 body 是单次流，只能 tee。后果：宿主从不读取的
   响应体在 DevTools 里没有 body；部分读取时只有已读前缀。请求体是完整的（transport 必然读完）。
   另：header 名排序后输出（Go 的 `http.Header` 是无序 map）。
4. **Cordis 树由 fiber 关系推导**。DSH 走原型链 + `registry.values()` + 事件钩子；Go 用 `Registry.Fibers()` +
   `Fiber.Parent()`/`Fiber.Context()` 得到同一棵树（同一排序：fiber uid 升序、无 fiber 的 Context 排最后）。
   后果：树的节点与顺序一致；DSH 里"影子 Context"（服务调用包装）在 Go 不存在，因此无需 `SHADOW` 解包。
   另：快照发布是同步的（DSH 用 microtask 合并），因此一个 mutation 突发会产生更多快照（内容相同、revision 更多）。
5. **`Runtime.enable`/`Debugger.enable` 跳过不支持的后端**。DSH 的每个 realm 都支持这些能力（Host 有 V8、Client 有
   浏览器），Go 的 Host realm 不支持（C 类 1）。Go 在 enable/disable 时只遍历 `state == "supported"` 的后端，而不是
   整体失败。后果：Host 目标的 `Runtime.enable` 仍然返回 `{}`，随后 `Runtime.evaluate` 等命令按 C 类 1 的文案报错；
   浏览器 Client realm 照常启用。（DSH 里这条分支不可达。）
6. **`Browser.getVersion` 的 `jsVersion` 为空**：Node 填 `process.versions.v8`，Go 宿主没有 V8。
7. **`Debugger.searchInContent` 使用 Go 的 `regexp`（RE2）**：DSH 在 V8 里用 `new RegExp(query, 'u'|'iu')`。
   后果：回溯引用、lookbehind 等 V8 专有语法会返回 Go 的编译错误而不是 JS SyntaxError；普通子串/正则搜索一致。
8. **`ClientSourceBackend` 的分块解码用 `base64.StdEncoding` + UTF-8 校验**：DSH 用 `Buffer.from(..., 'base64')` +
   `TextDecoder('utf-8', {fatal:true})`。非法 base64 与非法 UTF-8 的错误结果相同（"invalid content chunk" /
   "invalid UTF-8"），但错误对象类型是 Go error。
9. **同步等待代替 Promise**：CDP 请求在 Go 里阻塞等待 Client 响应（`bridge_runtime_rpc.go` 的 settle channel +
   `clientRuntimeTimeoutMs`），DSH 是 Promise。后果：同一 DevTools 连接上的并发请求串行化（DSH 由一个事件循环同样串行），
   超时文案逐字一致。
10. **`Runtime.callFunctionOn` 的参数对象按 Go 结构体传递**：`RuntimeCallArgument.Value` 用 session-format 值，语义与
    JSON 值一致；`undefined`/`unserializable`/`object` 三种 kind 与 DSH 相同。

## 测试

- `config_test.go`：默认值与限额、参数矛盾的五类错误文案、schema 默认值/字段集、行名与 inject。
- `protocol_test.go`：帧编码逐字节（字段序）、未知字段/版本/能力/批量错误文案、worker 帧与 control codec、
  Client 能力载荷解码顺序。
- `buffer_test.go`：批次序号/丢弃计数、未声明主题、状态替换与字节预算。
- `host_worker_test.go`：真实 kernel → 发布 Cordis 树 → `inspector` 服务查询 → HTTP discovery → 真实 WebSocket 上的
  `Page.enable`/`DSHInspector.getSources`/`Runtime.evaluate` 域错误/未知方法。
- `plugin_test.go`：真实 webServer+connection 挂载、`inspector` 服务、bootstrap 路由返回可解析的 bootstrap、
  DevTools 路由拒绝匿名、`__DSH_INSPECTOR__` 注入、缺服务时回滚。
- `network_store_test.go`：真实 HTTP 服务器的 fetch 捕获主题与载荷、transport 恢复、Cordis 树存储的 revision/投影/冻结。
- `cdp_domains_test.go`：真实 WebSocket 上的 DOM（getDocument/performSearch/getSearchResults/只读拒绝）、
  Client ingest 全双工（source/open → Runtime.enable/evaluate 往返 + response-acknowledged）、Network 重放与
  getResponseBody/getRequestPostData、未鉴权拒绝、超数量帧拒绝、超大帧（1009）、native 不可用与未知方法。
- `bridge_protocol_test.go`：Client Runtime 命令/结果编解码与校验文案、source 目录编解码与 base64 校验、
  Console 事件帧、SSE 增量解析、query peer 的 stale-source/撤销、NetworkStore 保留与淘汰。