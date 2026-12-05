status: done

# @deepseek-ai/dsh-experimental-liveshare（DSH v0.2.3-alpha.3）

可选 LiveShare owner bundle：把一个 Session 通过独立 Relay 以 view（只读驱动）或 write（受限写）两档分享出去，
fork 与附件上传是各自独立的开关。本包移植**宿主半边**（`src/index.ts` 与 `src/host/**`、`owner-gateway/**`、
`src/` 下宿主共享模块）；`src/client/**`（.tsx/.css/浏览器插件）不移植——前端原样来自 npm 发布产物
（CONVENTIONS §3）。

现在两波已合并：分享核心 + 上一波列在 A 类的 tunnel/relay authority/worker/viewer read·dispatch·fork·
lifecycle/access-policy/source-access/fork 围栏/shareable catalog/endpoint classification 全部落地。A 类为 0。

## 给使用者的 Go API

- `liveshare.PackageName` = `@deepseek-ai/dsh-experimental-liveshare`，`init()` 向 `internal/registry` 注册
  Loader 行；插件 `Name()` = `liveshare-share-host`，`Inject()` = `["connection"]`；`PackageVersion` =
  `0.2.3-alpha.3`（注册时上报 Relay 的版本）。
- 服务键 `liveshareShares`：`liveshare.Key`（`*liveshare.LiveshareShares`），14 个 Remote 方法一次注册。
- 所有者盘面/登录：`LoadOwnerState` / `WriteOwnerState`、`LoadOwnerCredential` / `SaveOwnerCredential`、
  `ClaimOwnerHost`、`NewOwnerAuthorizations`、四条 `/api/liveshare.owner*` 路由（同上一波）。
- 分享业务：`createOwnerShareOperations` + `OwnerShareOperations`（14 个操作的业务顺序、`liveshareShares/*`
  错误码与文案逐字照抄）。
- Relay 传输与权威：`CreateRelayTransport` / `RelayFetchDefault` / `CloseRelayFetch`、
  `NewRelayAuthority`（`ReadRelayAuthority` / `RefreshRelayAccess` / `DrivableModeOf` / `ViewerAdmitted` /
  `ApplyRelayAccess` / `InvalidateRelayAccess` / `ForgetRelayAccess`）、`RequesterStillAdmitted`、
  `AdmissionNarrowed`。
- 隧道：`NewTunnelSupervision`（注册/等待/过期定时器/欠行投递/标题对账/凭据探测/claim/连通性与发布检查）、
  `NewTunnelWorker` / `RunGatewayWorker`（gateway 工作循环）、`RegistrationURL`、`RelayRefusal`、
  `RetryBackoffNext`、`NewPendingRpc`；独立可执行形态 `liveshare.Main(stdin, stdout)`（见偏差 12）。
- 看护面：`CreateViewerReadService`（`Answer` / `CloseShare` / `CloseViewerStreams` / `RecheckAdmission`）、
  `NewViewerAccessPolicy`（`CreateViewerAccessPolicy`，注册为 `share-viewer` 策略）、`NewViewerFork`、
  `NewViewerLifecycle`、`ParseViewerRequest`、`ReadViewerAsset`、`NewSourceAccess`、
  `InstallSourceSessionAccess` / `InstallHostForkEnforcement` / `PreflightForkChild`、`NewForkRegistry`、
  `DecideFork` / `ForkToolDecisionOf` / `ForkToolGuard`、`SharedToolNames` / `DescribeSharedTool`、
  `ShareableViewerCatalog`、`VIEWER_ENDPOINT_CLASSES` 的 Go 表（`viewerEndpointClasses`）与
  `AssertSameViewerActions` 载入断言。

## Remote 清单

`liveshareShares/` + `create`、`addSessions`、`list`、`reconnect`、`stop`、`updatePermissions`、`setCapabilities`、
`capabilities`、`relay`、`setRelay`、`identity`、`audit`、`testRelay`、`testPublish`。全部 `invocation: direct`、
无 `signal`、有参数的方法只带一个 JSON 参数 `request`（`reconnect` 结果为空）。测试同时校验 Go 注册与已发布
`lib/typert.remote-client.js` 的方法集合。

## 文件对照

| DSH | Go | 状态 |
| --- | --- | --- |
| `src/index.ts`、`src/host/share-host.ts` | `index.go` | 已移植（完整装配：relay authority、tunnel、viewer read、source access、fork 围栏、`agent/created`、`agent/pre-step`、`share-viewer` 策略、启动恢复/注册/claim/探测、卸载顺序） |
| `src/host/owner-share-operations.ts` / `share-operations.ts` / `share-remote.ts` | `owner_share_operations.go` / `share_operations.go` / `share_remote.go` | 已移植（上一波） |
| `src/host/owner-http-routes.ts` / `owner-persistence.ts` / `owner-credential-file.ts` / `owner-host-claim.ts` / `owner-authorization.ts` | 同名 `*_*.go` | 已移植（上一波） |
| `src/host/owner-types.ts` / `wire-json.ts` / `base64-url.ts` / `bundle-titles.ts` / `relay-url.ts` / `viewer-assets.ts` / `viewer-capability-selection.ts` | `owner_types.go` / `wire_json.go` / `base64_url.go` / `bundle_titles.go` / `relay_url.go` / `viewer_assets.go` / `viewer_capability_selection.go` | 已移植 |
| `src/owner-identity.ts` / `src/share-api-types.ts` | `owner_identity.go` / `share_api_types.go` | 已移植 |
| `src/host/relay-fetch.ts` | `relay_fetch.go` | 已移植（per-host `http.Transport`：连接池归宿主所有、强制 HTTP/2、按进程代理策略） |
| `src/host/relay-h2-idle.ts` | `relay_h2_idle.go` | 行为等价（见偏差 13） |
| `src/host/relay-authority.ts` | `relay_authority.go` | 已移植 |
| `src/host/tunnel-supervision.ts` | `tunnel_supervision.go` | 已移植 |
| `src/host/tunnel-worker.ts` | `tunnel_worker.go` | 已移植（监督状态机；进程换成受监督 goroutine，见偏差 12） |
| `src/owner-gateway/worker.ts` | `owner_gateway_worker.go` | 已移植（每 share 一条 WebSocket、心跳、重连退避、frame 解析与应答、pending RPC） |
| `src/owner-gateway/cli.ts` | `owner_gateway_cli.go` | 已移植（`Main`：stdin/stdout JSON 行通道；宿主默认走进程内通道） |
| `src/owner-gateway/pending-rpc.ts` / `retry-backoff.ts` / `relay-refusal.ts` / `registration-url.ts` | `pending_rpc.go` / `retry_backoff.go` / `relay_refusal.go` / `registration_url.go` | 已移植 |
| `src/host/viewer-read.ts` | `viewer_read.go` | 已移植 |
| `src/host/viewer-dispatch.ts` | `viewer_dispatch.go` | 已移植 |
| `src/host/viewer-lifecycle.ts` | `viewer_lifecycle.go` | 已移植 |
| `src/host/viewer-fork.ts` | `viewer_fork.go` | 已移植 |
| `src/host/viewer-access-policy.ts` | `viewer_access_policy.go` | 已移植 |
| `src/host/viewer-principal.ts` | `viewer_principal.go` | 已移植 |
| `src/host/viewer-capability-types.ts` | `viewer_capability_types.go` | 已移植（类型别名） |
| `src/viewer-channel.ts` | `viewer_channel.go` | 已移植 |
| `src/read-budgets.ts` | `read_budgets.go` | 已移植 |
| `src/host/source-access.ts` | `source_access.go` | 已移植 |
| `src/host/source-sessions.ts` | `owner_types.go`（`PrimarySessionIDOf`） | 已移植 |
| `src/host/shared-tools.ts` | `shared_tools.go` | 已移植 |
| `src/host/fork-registry.ts` | `fork_registry.go` | 已移植（跨进程写锁 + 原子替换 + 逐字节文档） |
| `src/host/fork-policy.ts` / `fork-ceiling.ts` / `fork-errors.ts` / `fork-tool-guard.ts` / `fork-enforcement.ts` | `fork_policy.go` / `fork_ceiling.go` / `fork_errors.go` / `fork_tool_guard.go` / `fork_enforcement.go` | 已移植 |
| `src/fork-lineage.ts` | `fork_lineage.go` | 已移植 |
| `src/host/shareable-catalog.ts` | `shareable_catalog.go` | 已移植（见偏差 14） |
| `src/endpoint-classification.ts` | `endpoint_classification.go` | 已移植（211 条分类表逐条转写；载入断言 `AssertSameViewerActions`） |

`src/client/**`、`*.tsx`、`*.css`、`tsdown.config.ts`、`README*`：不移植（浏览器代码与构建脚本/文档）。

## 测试

`go test -tags gtk3 -count=1 ./packages/experimental/liveshare/... ./packages/experimental/liveshare-protocol/...`
全绿（约 4 s）；`gofmt -l` 为空、`go vet -tags gtk3` 干净、`go build -tags gtk3 ./...` 绿。全部网络测试用
`httptest` + 环回假 Relay（HTTP 与 WebSocket），不触外网。

| 覆盖 | Go 测试 |
| --- | --- |
| owner 状态文件逐字节格式、凭据、claim、授权、登录 4 路由、14 操作业务顺序 | 上一波的 `owner_*_test.go` |
| 退避表与三个上限、注册 URL 的参数顺序/编码/协议版本/能力、Relay 拒收状态集、pending RPC 的 token+share+socket 相关性与重连复用 id、`requesterStillAdmitted` 三类 ACL、`admissionNarrowed` 四个方向 | `relay_test.go` |
| Relay 权威：采纳 200 状态帧（请求路径/凭据头、share 记录更新、tier 取窄）、404/410/401/403/5xx/坏 JSON/不可达各自的 failure 码、窄化后停轮与 sandbox 对账、旧版本帧不覆盖已持有的新状态 | `relay_test.go` |
| gateway worker：WebSocket 握手（路径/查询/`authorization`/`x-liveshare-owner-credential`）、`share-connected`、转发读与应答回写、取消传播、access-state 采纳、未知帧被应答、403 握手停止重连 | `gateway_worker_test.go` |
| tunnel 监督：连通性（可答/不可答）、凭据探测采纳 Relay 的 horizon、发布检查（接受/拒绝/未决）、claim 的逐 share token+凭据、Relay 行删除（含 404）、欠行投递与状态重写、无凭据不 claim | `gateway_worker_test.go` |
| fork registry：两空格/0600/成员序逐字节文档、损坏文档拒绝重写、per-child 安装门、认领者/查看者/撤销/未知子、逻辑请求的保留-重放与重启读回 | `fork_registry_test.go` |
| fork 决策顺序与五类拒绝、read/write ceiling、围栏路径未确认即拒、guard 的归属/安装/错误身份、shared-tools 路径与 edit 校验、lineage 值与 answer 注入 | `fork_registry_test.go` |
| viewer channel 五种请求校验与两种客户端信封、dispatch 的 call/stream-open/stream-next/批量/end/stream-cancel/资产门（source map 与顶层文件）、lifecycle 的按 share/按 viewer 释放、access policy 的绑定集合/explain/写拒绝、插件暴露端点、source-access 的守卫码、catalog 的排除表与 locale 标题 | `viewer_plane_test.go` |
| 装配后的真实链路：`create` 在环回 Relay 上完成注册（查询含 shareId/sessionId/accessMode/sessionMode/ownerDisplayName）、share 落盘 online 并可 list、`testRelay` 不再答 unavailable、`testPublish` 转发 Relay 决定、`stop` 通知 Relay 并删除本地记录；过期凭据仍拒绝且不注册 | `share_host_test.go` |
| 真实 Loader 组合：`testdata/cordis.patch.yml`（DSH 原文）+ `!!js process.env.*` 覆盖 → 行激活、服务/路由/Remote 落地、claim 建立、卸载后全部撤销 | `index_test.go` |

## 偏差

1. **配置没有 Schemastery schema**：DSH 的 liveshare 插件只导出 `type Config`（无 `Schema`），Go 也不声明
   schema，`Activate` 直接读补丁给出的对象；`!!js process.env.*` 由 `third_party/loader` 求值。补丁读出来的
   config 是 `*sf.Object`（有序，D12），`parseConfig` 用 `sf.Members` 读取，因此有序对象与普通 Go map
   取值完全一致（不丢成员、不改语义）。
2. **环境变量**：`LIVESHARE_*` 按原名读取；默认状态文件走 `homepaths.ResolveDshHome("", nil)`（`ZEOKEEL_HOME`
   → `~/.zeokeel`）。**用户可见后果**：默认落在 `~/.zeokeel/liveshare/owner-shares.json`，其余路径与 DSH 相同。
3. **有序 map**：DSH 用 `Map` 插入序决定状态文件数组顺序；Go 用 `OrderedMap[T]`，写入顺序与 DSH 一致。
4. **`Date.parse` 口径**：只实现 ISO-8601 系列；遗留语法不支持（协议包同条）。
5. **`JSON.stringify(x, null, 2)` 等价**：`SetEscapeHTML(false)` + 两空格 + 去尾换行，逐字节对齐。
6. **`Number.isSafeInteger`**：请求数值按安全整数校验。
7. **枚举解码在网关注入点**：Go 的 `encoding/json` 忽略未知键、非法枚举落到操作里拒绝；错误码相同。
8. **`stop` 的 fork 撤销错误**：Go 在撤销失败时立即返回（记录仍在，可重试）；DSH 继续删除记录并抛出。
9. **`probeProcess`**：POSIX 用 `syscall.Kill(pid,0)`（EPERM 视为存活），Windows 用 `OpenProcess`。
10. **协作方以接口注入**：`TunnelSupervision` / `RelayAuthority` / `ViewerReadService` /
    `ForkRegistryService` / `SourceAccess` 在 `owner_types.go` 声明，`index.go` 装配真实实现；不再有占位
    seam。**用户可见后果**：无——上一波「create 答 owner-login-required、testRelay 答 relay-unavailable」
    的临时状态已消失，只有未登录/Relay 不可达时仍按 DSH 答对应错误。
11. **`share-viewer` principal 的载体**：DSH 用 `PrincipalMap` 声明合并把 `{shareId, actor}` 挂在 principal
    上；Go 无声明合并，因此在 `packages/typert/protocol.Principal` 增加两个可选字段
    （`shareId`/`actor`，`omitempty`），仅 `share-viewer` 填写。**用户可见后果**：无（其他 principal 的线上
    形状不变；这是本波唯一范围外改动，纯增量）。
12. **worker 进程模型**：DSH 用 `child_process.fork` + Node IPC 跑 `owner-gateway/cli.js`；Go 单二进制不
    能执行 TS，因此 `TunnelWorker` 以受监督 goroutine 运行同一个 worker，通道是内存实现，而
    `owner_gateway_cli.go` 仍提供 stdin/stdout JSON 行的独立入口。**用户可见后果**：注册、心跳、frame
    语义、重连退避、崩溃重放、shutdown 顺序一致；差别只在「worker 崩溃」表现为 goroutine 退出而非进程
    退出（重启日志里的 `code=0 signal=null`）。C 类（产品决定：单二进制、不随包附带 Node）。
13. **HTTP/2 idle 守卫**：undici 会把空闲 h2 关闭作为 `InformationalError` 抛到进程 fail-loud 路径，DSH 用
    diagnostics channel 吞掉；Go 的 `net/http` 不把空闲连接关闭暴露给调用方并会透明重建连接，故
    `RunRelayH2Scoped` 为恒等函数，`IsRelayH2IdleTimeout` 保留同一判据供诊断/日志使用。**用户可见后果**：
    无（Relay 请求仍走独立 `http.Transport`、保持 HTTP/2）。
14. **插件标题读取**：DSH 用 Node 解析在 `node_modules` 里找 `package.json`/`locale/*.json`；Go 构建内嵌
    前端产物、没有 node_modules，故 `ReadPluginMetadata` 只在部署提供
    `ZEOKEEL_PLUGIN_PACKAGES_DIR` 时读同一批文件，其余回落到 `BundleTitlesOf(pluginManager)` 提供的
    bundle 标题。**用户可见后果**：分享对话框对「不在任何 bundle 里的第三方插件」显示 namespace 而非产品
    名；随附 bundle 内的插件不受影响。
15. **`viewer-channel`/`ViewerAnswer` 归属**：上一波在 `viewer_assets.go` 里先声明的两个类型现在由
    `viewer_channel.go` 拥有，`viewer_assets.go` 复用同一声明（不再有重复形状）。
16. **测试替身**：`fakeRelay`/`stubTunnel` 等旧测试替身补上了扩宽后的接口方法（只加方法，不放宽断言）。

## 未移植

无。

## 未移植（非宿主行为）

- `src/client/**`（`ShareDialog.tsx`、`ManageSharesDialog.tsx`、`viewer-*.tsx`、`*.module.css`、`client/*.ts`
  浏览器插件、`client/locales.ts`）：前端原样来自 npm 发布产物。
- `tests/*.client.spec.ts`、`tests/three-mode-web-harness.ts`、`tests/viewer-fixture.client.ts`：浏览器测试夹具。
- `tsconfig*.json`、`tsdown.config.ts`、`locale/*.json`、`README*`、`icon.svg`：构建脚本、文案资源与文档。

## 平台或环境限制（B 类）

- **真实 TLS / HTTP/2 Relay**：本机没有可用的 DSH Relay 部署，`https`/`h2` 的真实端到端（证书、代理、
  服务端 h2）无法取得证据。实现按 DSH 的 transport 形状落地（强制 HTTP/2、按进程代理策略、5 s 读预算），
  并以 `httptest` 环回假 Relay（HTTP + WebSocket）覆盖注册、探测、claim、删除与转发读。**用户可见后果**：
  指向真实 `https` Relay 的首次连通性/发布检查未经本机验证；失败会按 DSH 原文报 `relay-unreachable` 或
  `relay answered registration status=<n>`，不会静默。
- **真实 Relay 的 ACL/审计语义**：`__liveshare/requests`、`owner-registration-check`、`share/claim`、
  `share` 删除的行为用假服务逐字段校验（状态、头、体），Relay 侧的真实 ACL 计算不在本仓库范围内。
  **用户可见后果**：无（权威始终以 Relay 答案为准）。
- **Windows/macOS 真机**：`process_alive_windows.go` 的 `OpenProcess` 判活只有交叉编译/vet 证据（上一波
  D14/D24 口径）。**用户可见后果**：非 Linux 上的「同目录第二个宿主」判活未经真机验证。