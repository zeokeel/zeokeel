# 03 系统架构

## 3.1 总体结构

```
                 浏览器（Web / H5）          MCP 客户端（Claude、Cursor、企业 Agent）
                      │ HTTPS + 会话 Cookie         │ HTTPS + Bearer token（MCP 2026-07-28）
┌─────────────────────▼─────────────────────────────▼───────────────────────────┐
│ zeokeel 进程                                                                    │
│                                                                                │
│  ┌──────────────┐ ┌───────────────┐ ┌───────────────┐ ┌──────────────────────┐ │
│  │ web          │ │ httpapi       │ │ mcpserver     │ │ oauth / auth         │ │
│  │ 静态资源      │ │ /api/call     │ │ /mcp/...      │ │ /oauth、/auth、       │ │
│  │ /confirm 页面 │ │ /api/caps     │ │               │ │ /.well-known         │ │
│  └──────────────┘ └──────┬────────┘ └──────┬────────┘ └──────────────────────┘ │
│                          └────────┬────────┘                                   │
│                    ┌──────────────▼───────────────┐                            │
│                    │ registry（能力注册表 + 调用管道）│                            │
│                    └──────────────┬───────────────┘                            │
│     ┌───────────┬─────────────┬───┴────────┬─────────────┬──────────────┐      │
│  ┌──▼────┐ ┌────▼─────┐ ┌─────▼─────┐ ┌────▼─────┐ ┌─────▼──────┐ ┌─────▼────┐ │
│  │ data  │ │ authz    │ │ workflow  │ │ schema   │ │ platform   │ │ files /  │ │
│  │ 查询与 │ │ 权限计算  │ │ 流程、审批 │ │ DSL 与    │ │ 用户、组织 │ │ search   │ │
│  │ 写入   │ │          │ │ 定时、队列 │ │ 迁移引擎  │ │ 应用、设置 │ │          │ │
│  └──┬────┘ └────┬─────┘ └─────┬─────┘ └────┬─────┘ └─────┬──────┘ └─────┬────┘ │
│     └───────────┴─────────────┴──────┬─────┴─────────────┴──────────────┘      │
│                         ┌────────────▼─────────────┐                           │
│                         │ snapshot（编译后的应用快照）│  expr（CEL）               │
│                         └────────────┬─────────────┘                           │
│                         ┌────────────▼─────────────┐                           │
│                         │ store（连接池、事务、角色） │                           │
│                         └────────────┬─────────────┘                           │
│  worker：任务队列消费者、定时器、outbox 投递、回填、清理、组织同步（同一进程）        │
└──────────────────────────────────────┼─────────────────────────────────────────┘
                                       │
                       PostgreSQL 19（platform + app_<key>*）        附件：本地磁盘 / S3
```

## 3.2 组件职责

每个组件对应 `internal/` 下的一个顶层包。**依赖方向只能从上到下**（见 3.3），CI 用 `go-arch-lint` 风格的自写检查（`tools/archcheck`）强制。

| 组件 | 包 | 职责 | 不做什么 |
|---|---|---|---|
| web | `internal/web` | 内嵌并提供前端静态资源（`embed.FS`）；SPA 路由回退（含应用站点 `/a/*`、`/t/*`，构建工作室 `/studio/*`，第 10.12 节）；应用站点的移动端 302（`/a/*` → `/m/a/*`，第 12.12.5 节）；确认页 `/confirm/{id}`、OAuth 授权页 `/consent/{id}` 的外壳；安全响应头（第 16.2 节） | 不含业务逻辑 |
| httpapi | `internal/httpapi` | `/api/call/{capability}`、`/api/capabilities`、`/api/openapi.json`；BFF 会话认证；CSRF（`Origin` 校验） | 不直接调用 data、authz |
| mcpserver | `internal/mcpserver` | 基于官方 Go SDK 的无状态 Streamable HTTP 服务；端点路由；Origin 中间件与 scope 中间件（第 10.5 节）；把注册表快照映射为 MCP tools / resources / prompts；渐进式披露；MRTR | 同上 |
| oauth | `internal/oauth` | OAuth 2.1 授权服务器（zitadel/oidc `op`）；Protected Resource Metadata；CIMD；token 签发与校验 | 不管理用户 |
| auth | `internal/auth` | 本地登录、TOTP、WebAuthn、上游 OIDC/LDAP 登录、BFF 会话、重新认证 | |
| registry | `internal/registry` | 把各领域包提供的 `contract.CapabilitySpec` 组装为能力；注册表快照、调用管道（认证后的全部中间件）、确认闸门、错误映射；实现 `contract.Invoker` | 不知道 HTTP 和 MCP 的存在；不 import 领域包 |
| data | `internal/data` | 查询编译器、写入管道、公式、汇总、历史、导入导出 | 不做权限决策（调用 authz） |
| authz | `internal/authz` | 功能权限判定、行级谓词编译、字段权限、共享、平台角色 | 不访问业务表 |
| workflow | `internal/workflow` | Open Workflow 执行器、审批引擎、事件总线、定时器、任务队列、outbox | |
| schema | `internal/schema` | DSL 解析与校验、快照编译、迁移引擎（第 6 章）；测试环境的创建、同步、重置、清空（`internal/schema/testenv`，第 6.20 节） | |
| snapshot | `internal/snapshot` | 每个应用的不可变快照：保存各组件注册的编译产物（以接口或 `any` 形式）；加载、切换、通知 | 不 import 领域包，不解释编译产物 |
| platform | `internal/platform` | 用户、组织、用户组、应用注册、设置、通知、组织同步；**并承载第 20 章的计费（`billing*.go`）、Agent 任务/运行时（`agent_*.go`）、Skill（`skill*.go`）、MCP 按人授权（`mcp_grant*.go`）与个人助理路由**（未拆成独立包；原因见 3.3） | |
| files | `internal/files` | 附件存储（本地 / S3）、传输令牌、文本提取 | |
| search | `internal/search` | 中文分词、全文索引维护、检索 | |
| botchannel | `internal/botchannel` | 企业机器人的钉钉 / 飞书 / 企业微信长连接渠道：连接维持（租约、重连退避、状态回写）、入站去重与群聊 @ 过滤、按渠道上限分条与企业微信流式回复（第 23.6.3.1 节，ADR-397） | 不 import platform；渠道配置、凭据、问答经接口由 `cmd/zeokeel` 注入；协议客户端在 `internal/outbound/imbot` |
| expr | `internal/expr` | CEL 环境、函数库、编译缓存、成本控制、CEL → SQL 翻译 | |
| store | `internal/store` | 连接池（第 4.3 节）、事务封装、`SET ROLE`、会话变量、平台库仓储 | |
| crypto | `internal/crypto` | KEK/DEK、AES-GCM、密码哈希 | |
| obs | `internal/obs` | 日志、指标、追踪的初始化 | |
| config | `internal/config` | 配置加载与校验（第 15 章） | |
| contract | `internal/contract` | 跨包协作的共享接口与数据类型：`Principal`（v2 新增向后兼容字段 `Env`，3.9）、`Env`、`Call`、`Result`、`CapabilitySpec`、`Invoker`、`TokenVerifier`、`SessionVerifier` 等（3.3）；跨层传递的 `context` 值（流程链深度 `WithChainDepth` / `ChainDepth`） | 只有类型、接口与 `context` 存取函数，不含业务实现 |
| run | `internal/run` | 带取消与错误收集的 goroutine 封装（第 2.6 节） | |
| outbound | `internal/outbound` | 统一的出站 HTTP 客户端：协议限定、超时、重定向次数、响应大小上限、请求记录（第 16.6 节） | 不含业务逻辑 |
| httpx | `internal/httpx` | HTTP 适配层共享工具：按 `server.trusted_proxies` 解析客户端 IP（第 15.1.2 节）、按 IP 的令牌桶限流（第 16.1 节）；供 `httpapi` / `auth` / `oauth` / `botweb` 共用 | 不含业务逻辑；只依赖标准库与 `golang.org/x/time/rate`，不 import 其他 internal 包 |
| assistant | `internal/assistant` | AI 构建助手（可选模块，第 14 章）：对话、提议生成与自动修复循环、追问、AI 示例数据；同时提供 Agent 模型接入与用量/配额存储（`PGStore`/`AtomicUsageCounter`） | 核心组件不得依赖它 |
| botweb | `internal/botweb` | 企业机器人的公网入口 `/bot/*`：网页嵌入聊天页与访客问答（SSE、限流）、微信服务号回调（验签、加解密、被动回复与客服消息）（第 23.6.3.2 节，ADR-409） | 不 import platform；机器人、渠道与问答经接口由 `cmd/zeokeel` 注入；服务号协议在 `internal/outbound/wxmp` |
| browser | `internal/browser` | 浏览器插件 BrowserBridge（WSS）、动作/结果协议与 `Evaluate` 内部 API；确认队列经 `Confirmer` 接口交由注入方（第 20.6.5 节） | 不 import 其他第 1 层包；不 import platform/registry（由 `cmd/zeokeel` 适配） |

## 3.3 依赖层次

```
第 1 层（入口）     web  httpapi  mcpserver  oauth  auth  browser  botweb
第 2 层（编排）     registry
第 3 层（领域）     data  authz  workflow  schema  platform  files  search  assistant  federation  botchannel
                   （第 20 章的 agent/billing/skill 目前实现于 internal/platform 内，未单独拆包）
第 4 层（基础）     snapshot  expr
第 5 层（设施）     store  crypto  obs  config  outbound  sandbox  httpx
第 6 层（共享）     contract  run
第 7 层（品牌）     brand（只读品牌事实与派生标识，不 import 任何 internal 包）
```

**用户隔离运行时相关的包（ADR-148、第 20 章）：**

| 包 | 层 | 职责与实现位置 |
|---|---|---|
| `sandbox` | 5（设施） | 用户隔离运行时：namespace/cgroup/overlay/pivot_root、`exec`、进程组回收、`doctor` 自检、veth/nft 网络与桥注入；只依赖标准库、`x/sys`、`contract`/`run`，不 import 任何领域包 |
| `browser` | 1（入口） | 浏览器插件的 WSS `BrowserBridge` 与动作分发；与 `httpapi` 同为入口组件，**不 import 其他第 1 层包** |
| 计费 / Skill / Agent | 3（领域） | **未拆独立包**：`billing*.go`、`skill*.go`、`agent_*.go` 位于 `internal/platform`，与平台用户/组织/设置同包；经 `cmd/zeokeel` 注入的接口与 `internal/assistant` 模型/配额存储、`registry` 调用器、`sandbox` 运行时协作。原规格（ADR-148 初期）计划的 `internal/agent`、`internal/billing`、`internal/skill` 三包未创建，避免为拆包引入大量跨包循环；若未来拆包，按 3.3 规则补注入边 |

> **层次理由：** `sandbox` 放第 5 层是因为它只依赖标准库、`x/sys`、`contract`/`run`，不含领域逻辑；`httpx` 放第 5 层是因为它只依赖标准库与 `golang.org/x/time/rate`，被第 1 层的 `httpapi` / `auth` / `oauth` / `botweb` 共用，不含领域逻辑；`assistant` 放第 3 层，Agent 模型接入经 `platform.AgentModel` 接口由 `cmd/zeokeel` 适配 `assistant`（platform 不 import assistant）；registry 调用经 `contract.Invoker` 注入；计费/配额/Skill 作用域与 Agent 调度都在 platform 包内直接协作。**已知例外**：`platform`（3）直接 import `sandbox`（5）并使用其类型（`Limits`/`SessionPaths`/`BridgeMount` 等）；这是向下依赖，层次合法，但未按规则 2 抽成 platform 自有类型/接口（`runtime_*` 适配层直接复用 sandbox 结构），记录为架构残余，后续可收口。

规则（`tools/archcheck` 按 import 关系检查）：

1. 包只能 import 层次比自己低的包；**禁止**同层 import 和反向 import。`cmd/zeokeel` 不受此限制，负责组装与注入。
2. 同层或向上的协作一律通过接口：接口定义在**调用方**包中（只有一个调用方时）或第 6 层 `internal/contract` 中（多个调用方共用时），实现由 `cmd/zeokeel` 注入。调用方**禁止** import 实现方包；"通过某包的接口" 而 import 该包不算注入。
3. `snapshot` 只保存各组件在构建快照时注册的编译产物（以 `contract` 中的接口或 `any` 形式），不 import 领域包；各组件取回自己的产物后断言为自己的类型。
4. 第 1 层组件之间不 import：`httpapi`、`mcpserver` 通过 `contract.TokenVerifier`（由 `oauth` 实现）校验 Bearer token，通过 `contract.SessionVerifier`（由 `auth` 实现）校验浏览器会话。
5. 领域包以 `contract.CapabilitySpec`（字段与第 10.1.1 节 `Capability` 一一对应，`Principal`、`Call`、`Result` 也定义在 `contract` 中）描述自己提供的能力，由 `registry` 组装为 `registry.Capability`；领域包不 import `registry`。
6. 新增注入边必须修改下表并通过评审。

允许的注入边（同层、向上，以及 registry 调用领域包——registry 不 import 领域包，第 3.2 节——的全部协作；向下的普通 import 不列出）：

| 调用方 → 实现方 | 接口 | 用途 |
|---|---|---|
| data → authz | `data.Decider` | 功能权限、行级谓词、字段权限判定（第 7.3 节、第 7.5 节）；附件上传权限 `FileUploadAllowed`（第 8.11 节、第 13.1.3 节） |
| data → workflow | `data.ApprovalStarter` | 写入管道检查审批锁、创建流转审批实例并加审批锁（第 7.5 节第 6、16 步，第 11.5 节） |
| data → files | `data.Linker` | 写入管道写 `file_link` 前校验文件、移除关联后释放文件（第 13.1.3 节） |
| data → files | `data.FileStore` | 导入读取上传的文件、导出写出结果文件（第 7.12 节） |
| files → data | `files.Visibility` | 附件所属记录与字段对当前用户是否可读（第 13.1.4 节）；`UploadTarget` 解析上传目标字段并判定上传权限（data 内部经 `data.Decider.FileUploadAllowed` 交给 authz，第 13.1.3 节第 1 步） |
| search → data | `search.Visibility` | 可检索范围（`Searchable`）、检索结果按行级谓词与字段读规则过滤（`Visible`，第 13.2.3 节）；建索引时以系统上下文读取记录当前值（`Document`，第 13.2.2 节） |
| workflow → data | `workflow.ApprovedTransitionRunner` | 审批通过后以系统上下文执行流转（第 11.5.2 节）；实现方必须在写入业务数据前于同一事务调用 `Claim` |
| workflow → data | `workflow.ApproverFieldsWriter`、`workflow.ApproverFieldSchemas`（可选接口，同一注入边） | 审批人填写字段：data 在写事务中先调用 `Claim`（任务决定）再写记录；`approval.get` 的可填字段 schema（ADR-073） |
| workflow → data | `workflow.RecordSummaries` | 审批页读取关联记录的摘要（按查看者范围裁剪，第 11.5.2 节） |
| workflow → data | `workflow.SLAFieldWriter`（`SetSLAFields`） | 服务时限写回字段（第 11.12 节，ADR-091）：以系统身份写 `sla[].fields` 的截止时间与状态，跳过字段可写性检查，走公式、约束、变更历史（action `sla`）与 `record.updated` 事件；记录已删除时不写 |
| workflow → registry | `contract.Invoker` | `call: zeokeel`（`ChannelWorkflow`）、发送通知 |
| workflow → registry | `workflow.ApprovedCallInvoker`（`InvokeApproved`） | 审批通过后以冻结的发起人身份执行 `frozen_call`：第 ②–⑥、⑧ 步，跳过第 ⑦ 步且不再创建审批（第 10.6.4 节） |
| workflow → registry | `workflow.CapabilityInfo` | 按当前注册表快照查询能力的 `Kind` 与 `Idempotent`（DSL 校验与 `call: zeokeel` 的幂等键，第 11.4.2 节） |
| workflow → platform、authz | `workflow.Directory` | 审批人解析与表达式中的 `user`：用户信息、角色成员、直属上级、部门负责人；M3 起另有 `ManagerChain`、`DepartmentLeaders`、`DepartmentSupervisor`、`PositionHolders`、`RoleInDepartment`、`ActiveDelegate`（组织审批与委托，ADR-072、075；第 11.5 节、第 5.15.1 节） |
| registry → authz | `registry.Decider` | 第 ⑤ 步能力级授权（第 8.11 节）；`authz.Decider` 实现，平台能力再交给 `platform.Authorizer`（见下行） |
| authz → platform | `authz.PlatformAuthorizer` | `platform.*` 能力按第 8.11 节 "平台能力" 表判定 |
| registry → platform | `registry.AppStates`、`registry.ConfirmStore`、`registry.ServiceAccounts`、`registry.CallLogSink` | 第 ② 步应用状态与 `mcp.client_policy`（第 10.9.3 节）；第 ⑦ 步确认与幂等行（第 10.6.3 节）；服务账号判定（第 10.6.1 节）；第 ⑩ 步调用日志（第 10.8 节） |
| registry → workflow | `registry.ApprovalStarter`（`StartCapabilityApproval`） | `Confirm = approval` 的能力创建审批实例（第 10.6.4 节） |
| registry → schema | `registry.RiskReporter` | `<app>.dsl.publish`、`<app>.migration.resume` / `abort` 按迁移计划取实际风险，critical 时确认要求重新认证（第 6.15 节、第 10.1.2 节） |
| platform → registry | `platform.ConfirmedInvoker`（`InvokeConfirmed`）、`platform.CapabilityCatalog` | 确认页执行冻结的调用（第 10.6.3 节第 4 步）；确认页展示能力名称、所属应用与 inputSchema |
| platform → schema | `platform.AppLifecycle`（可选实现 `platform.AppDraftImporter`）、`platform.AppInfo` | 应用创建（含 `stage: draft` 与测试环境创建）、丢弃、删除、导出、导入任务入队（第 6.19、6.20 节）；升级导入把导出包存为已有应用的草稿并生成计划（第 6.19.3 节，ADR-097）；读取应用快照中的 MCP 阶段、`approvalDecideConfirm`、角色 ID 与 `branding`（`platform.app.list` 的应用卡片，第 10.13 节） |
| platform → cmd/zeokeel（模板目录） | `platform.TemplateCatalog` | `platform.template.list` / `get` 读取内置模板的元数据、范围清单与 DSL 文本（第 14.8 节）；由 `cmd/zeokeel` 包装 `dsl/templates` 实现（`dsl/templates` 不属于 `internal/` 分层，platform 不直接 import 它） |
| platform → oauth | `platform.ConsentBackend` | `platform.consent.get` / `decide`（第 9.3.6 节）：能力由 platform 提供，读取与决定授权请求由 oauth 实现。用户停用、`platform.user.revoke_sessions`、撤销授权不经注入边：platform 在自己的事务中删除 `platform.web_session`、吊销 `platform.oauth_grant` 并发送 `auth_revoked`，oauth / auth 在事件处理中清空缓存（第 4.3 节） |
| oauth → auth | `contract.SessionVerifier` | 授权端点识别当前浏览器会话用户（第 9.3 节） |
| schema → authz | `schema.PolicyCompiler` | 快照编译时编译权限、生成 RLS 策略（第 8.10 节） |
| schema → authz | `uimanifest.Permissions`（`internal/schema/uimanifest`） | `<app>.ui.manifest` 读取调用者的有效角色、对象可读性与字段访问级别（第 12.3.1 节） |
| schema → platform | `uimanifest.SavedViews` | `<app>.ui.manifest` 返回当前用户的保存的视图（第 12.9 节） |
| schema → data | `exec.Calculator` | 回填时重算公式、汇总并写回（第 6.11.1 节） |
| schema → registry | `dsl.CapabilityCatalog`（`schema.Deps.Capabilities`） | 草稿校验与发布时按当前注册表快照检查流程 `call: zeokeel` 调用的其他应用与平台能力（存在、MCP 暴露、query 或 Idempotent，第 5.16 节第 5 步） |
| snapshot → schema | `snapshot.Loader` | 读取应用当前快照的原始输入（第 3.8 节） |
| snapshot → schema、authz、data | `snapshot.Compiler` | 构建快照时各组件注册编译产物（第 3.8 节，本节规则 3） |
| workflow → schema | `workflow.DefsSource` | 读取应用当前发布版本与指定版本的流程、审批定义（实例按启动时版本解释，第 11.4.2 节） |
| expr → platform | `expr.Org` | `isSubordinateOf` / `inDepartment` 的内存求值（第 5.15.2 节） |
| expr → platform | `expr.Calendars`（`Calendar(ctx, name)`） | 工作日函数 `isWorkday` / `workdaysBetween` / `addWorkdays` / `addWorkHours` / `workHoursBetween` 的内存求值与 SLA 计时读取平台工作日历（第 5.15.2 节，ADR-090）；cmd/zeokeel 以 `platform.calendar` 的进程内缓存实现，`cache_invalidate`（cache = `calendar`）与重连后失效 |
| schema → platform | `dsl.CalendarLookup`（`schema.Deps.Calendars`） | 草稿校验与发布时检查 `Application.spec.calendar` 与对象 `sla[].calendar` 引用的日历存在（第 5.16 节，ADR-090）；读取失败时不拒绝 |
| workflow → platform | `workflow.ChannelSource` | 读取通知渠道（`notify.channels`，密钥已解密，第 15.1.2 节） |
| workflow → platform | `workflow.IMDirectory`（`IMTargets`） | IM 工作通知（`notify.im`）读取开启工作通知的企业微信 / 钉钉 / 飞书身份源（应用 Secret 已解密）与接收人的 `im_user_id`（第 11.3 节，ADR-084）；由 `cmd/zeokeel`（`wire_im.go`）包装 `platform.Service.IMTargets` |
| workflow → platform | `workflow.TodoWriter`（`UpsertApprovalTodos`、`OpenApprovalTodos`） | 统一待办索引（第 11.13 节，ADR-092）：`todo.sync` 处理器把审批与抄送任务写入 `platform.todo`，每小时对账读取仍为 open 的待办；由 `cmd/zeokeel`（`wire_todo.go`）包装 `platform.Service` |
| search → platform | `search.AppDirectory`（`SearchableApps`） | 全局搜索 `platform.search` 的应用范围（第 13.2.4 节，ADR-094）：调用者在正式版中有任一有效角色、active、已上线且当前快照中有声明 `search.fields` 的对象的应用，附应用与对象的显示名；由 `cmd/zeokeel`（`wire_todo.go`）以 `platform.Service.ProdAppsOf` 与快照实现 |
| botweb → platform | `botweb.Bots`（`WebByKey`、`MPChannel`、`Answer`、`Feedback`、`SetStatus`）、`MPSender`（`SendText`） | 网页嵌入与服务号（第 23.6.3.2 节，ADR-409）：按访问密钥 / 机器人 ID 读取渠道（服务号含企业应用凭据，明文只在内存）、回答与评价、回写服务号连通状态；由 `cmd/zeokeel`（`wire_botweb.go`）包装 `platform.Service` 的 `BotWebByKey` / `BotMPChannel` / `BotAnswer` / `BotFeedback` / `SetBotChannelStatus`；`MPSender` 为 `internal/outbound/wxmp.Client`（第 5 层，向下 import） |
| botchannel → platform | `botchannel.ChannelSource`（`Channels`）、`CredentialSource`（`Credentials`）、`StatusSink`（`SetStatus`）、`BotAnswerer`（`BotAnswer`） | 机器人渠道（第 23.6.3.1 节，ADR-397）：读取启用的钉钉 / 飞书 / 企业微信渠道、企业应用凭据（明文只在内存）、回写连接状态、回答提问；由 `cmd/zeokeel`（`wire_botchannel.go`）包装 `platform.Service` 的 `BotChannelsForKind` / `BotChannelAppCredentials` / `SetBotChannelStatus` / `BotAnswer`。租约与状态查询 `botchannel.PGStore` 经 `store.InTx` 访问（向下 import）；协议客户端 `internal/outbound/imbot`（第 5 层，向下 import） |
| platform → data、workflow | `platform.RecordHandover` | 离职交接与委托转交（第 9.7、9.8 节，ADR-076）：统计、以系统身份分批转移记录负责人与分享（data）、以原审批人身份转交待办并读取审批定义中写死的审批人（workflow）、复制应用角色绑定（应用 `role_binding`）；由 `cmd/zeokeel` 实现（`wire_handover.go`） |
| platform → workflow | `platform.ChannelPusher` | `platform.notification.send` 写入站内通知后在同一事务中入队渠道推送 |
| files → workflow | `files.Deps.EnqueueExtraction` | 上传完成时在同一事务中入队文本提取任务（任务队列，第 13.1.6 节） |
| workflow → federation | `workflow.MCPCaller`（`CallMCP`） | 流程 `call: mcp` 调用已登记的外部 MCP 服务（第 10.14.7 节） |
| federation → registry | `contract.Invoker` | `CallMCP` 把 `tools/call` 解析为 `platform.ext.*` 能力后走完整调用管道（第 10.14.7 节） |
| assistant → registry | `contract.Invoker` | 助手以当前用户身份调用能力（`ChannelAssistant`，`ClientID = web-console:assistant`，第 10.1.1 节、第 14 章）；AI 示例数据以 `Principal.Env = test` 调用测试环境的 `<app>.<obj>.create`（第 14.9 节） |
| assistant → registry | `assistant.Catalog` | 列出助手身份可调用的应用能力，生成工具集与系统提示词中的对象概览（第 14.3 节） |
| assistant → platform | `assistant.SettingsSource` | 读取 `platform.setting` 中的 `assistant.*` 模型接入参数（`api_key` 经 DEK 解密，运行时生效，第 14.2 节） |
| assistant → store | `assistant.Store`、`assistant.UsageCounter` | 会话与消息（`platform.assistant_conversation` / `assistant_message`）、每日 token 用量（`platform.quota_usage`，`kind = assistant_tokens`）。数据库实现 `assistant.PGStore`（经 `store.InTx` 以 `zeokeel_platform_rw` 访问，属向下 import），由 `cmd/zeokeel` 以运行时连接池创建并注入；助手的其他逻辑不直接访问数据库（第 14.1 节） |
| platform（Agent 运行时）→ sandbox | 直接 import `internal/sandbox`（向下，层次合法） | 用户隔离运行时 `Exec`/进程组回收/桥注入/网络/`Probe`/`doctor`（第 20.2、20.3.8、20.3.11 节）；`platform` 公开签名暂用 `sandbox.Limits`/`SessionPaths`/`BridgeMount`，**未按规则 2 抽接口**（已知架构例外；`sandbox` 不 import 领域包） |
| platform（Agent 运行时）→ registry | `contract.Invoker`（`lateInvoker{w.registry}` 注入） | 任务卡以受限身份调用业务能力（`ChannelAgent`）；沙箱内 `zeokeel-call` 经桥回到完整调用管道（第 20.3.11 节） |
| platform / cmd → assistant | `platform.AgentModel`（`Stream`，cmd `agentModelAdapter` 适配）；`platform.AgentQuota`/`AgentQuotaAtomic`（cmd `agentQuota` 适配 `assistant.PGStore`）；`platform.AgentBillingBinding`（cmd `agentBillingModel` 读 `assistant.*` 设置，冻结快照） | Agent 模型调用/用量/计费（第 20.3.1、20.5.5 节）；assistant 不 import platform，platform 不 import assistant，均由 `cmd/zeokeel` 适配注入 |
| assistant → platform（计费） | `assistant.Billing`（`Reserve`/`Settle`/`Release`；cmd `assistantBillingAdapter` 包装 `platform.BillingReserveCall/SettleCall/ReleaseCall`） | 构建/数据助手模型调用写 `usage_record`（第 20.5.5 节）；assistant 只依赖自身接口，cmd 注入 platform 实现 |
| workflow → platform（确认清理） | `workflow.Deps.ConfirmCleanup func(ctx) error`（cmd 注入 `platform.CleanupConfirmations`） | `auth_cleanup` 清理过期确认 + 恢复 approved 超时（幂等表→executed/failed+`agent_result`）+24h 删除（第 20.3.9 节；审计第十轮高 1） |
| browser → cmd/zeokeel（→ registry/platform） | `browser.Confirmer`/`RegisterHandler`/`Sink` 由 cmd `browserRuntime` 适配；`cmd` 转发到 `platform` 确认队列、`registry` 调用与 Agent 任务事件 | BrowserBridge 动作/确认/结果与 `platform.browser.*` 能力；`browser` 不 import `agent`/`registry`/`platform`（第 20.6.5 节） |
| sandbox → contract/run | 直接 import（向下） | `contract` 错误/结果、`run` goroutine 封装；不 import 领域包 |
| data、authz、workflow、schema、platform、files、search、botchannel → registry | `contract.CapabilitySpec`（数据结构，由 registry 读取） | 描述能力；registry 组装。应用能力在快照替换后由 `cmd/zeokeel` 调用 `registry.PutApp` 注册；平台能力在启动第 7 步由 `cmd/zeokeel` 收集各领域包的 `Specs()` 后调用 `registry.SetPlatform` 注册（不使用 `init()` 全局注册，第 10.3 节） |
| httpapi、mcpserver → oauth / auth | `contract.TokenVerifier` / `contract.SessionVerifier` | 第 1 层认证 |

- **环境维度不新增注入边（v2）：** 测试环境与正式版使用同一套组件与同一组注入边，区别只在 `Principal.Env` 与存储定位器返回的 `<sk>`（3.9）。authz 计算测试环境有效角色时读取正式版 `role_binding`（隐式应用管理员，第 6.20.6 节）在 authz 内部完成；workflow 对测试环境外部副作用的拦截在 workflow 内部完成（第 6.20.4 节）。
- **构建平台**：仅支持 Linux（x86_64/arm64，第 2 章）；v1.0.0 发布只构建/发布 linux/amd64（ADR-453）。`internal/sandbox` 直接使用 Linux `x/sys/unix`/netlink/SO_PEERCRED 且无 `!linux` stub；`cmd/zeokeel` 无条件 import 它，因此 `GOOS=darwin/windows` 不编译、不在支持范围（非 Linux 开发机请在 Linux 容器内构建/测试）。这是有意的平台限定，不是分层豁免。
- `contract` 中的跨层上下文值：流程链深度用 `contract.WithChainDepth(ctx, n)` / `contract.ChainDepth(ctx)` 经 `context.Context` 传递（workflow 发起能力调用前设置，data 写 outbox 事件时读取并写入扩展属性 `zeokeeldepth`，第 11.4.3 节），不定义在 workflow 包中（data 不能 import workflow）。

## 3.4 进程模型

- 一个二进制 `zeokeel`，子命令见第 15 章。`zeokeel serve` 启动服务。
- 同一进程中运行：HTTP 服务（单端口，默认 `:8080`）、后台 worker、listen 连接。
- 可以通过配置 `server.roles` 拆分：`[api, worker]`（默认两者都开）。例如两个实例只跑 api、一个实例只跑 worker。
- 多实例：无状态，无需会话粘滞。实例之间只通过 PostgreSQL 协调（NOTIFY、表、advisory lock）。
- 优雅退出：收到 SIGTERM 后停止接受新请求，等待进行中的请求最多 30 秒，worker 归还未完成的任务。

## 3.5 启动顺序

1. 加载并校验配置。
2. 初始化日志、指标、追踪。
3. 建立连接池；检查 PG 版本 ≥ 19.0；检查 `dsl.api_group` 等于品牌 `apiGroup`（不一致拒绝启动，第 5.2.4 节）；检查平台库结构版本：低于二进制要求则拒绝启动，提示运行 `zeokeel upgrade`；高于二进制要求时（回滚二进制、滚动升级），只要属于同一大版本即允许启动（兼容规则见第 15.4 节），否则拒绝启动。
4. 加载 KEK，解密 DEK。
5. 登记实例（`platform.instance`）。
6. 加载所有 `active` 应用的快照（并行，每个应用独立失败：加载失败的应用标记为不可用并告警，不影响其他应用）。
7. 构建能力注册表快照。
8. 启动 listen 连接（`LISTEN zeokeel_events, zeokeel_jobs, zeokeel_outbox`，第 4.3 节）。
9. 启动 worker。
10. 开始监听 HTTP 端口；`/readyz` 返回就绪（`/healthz` 只表示进程存活，第 15.9 节）。

## 3.6 一次请求的完整链路

以 MCP 客户端调用 `opportunity_win` 为例（假设应用 MCP 阶段为 `write`，第 10.9.3 节）：

1. `mcpserver` 收到 `POST /mcp/apps/crm`。Origin 中间件校验 `Origin`（第 10.10.1 节）；校验 `MCP-Protocol-Version`、`Mcp-Method: tools/call`、`Mcp-Name: opportunity_win`（Base64 哨兵格式 `=?base64?…?=` 先解码）与请求体一致，不一致返回 HTTP 400 + `-32020`（go-sdk 内置）。
2. `mcpserver` 通过 `contract.TokenVerifier`（`oauth` 实现）校验 Bearer token：签名、过期、`aud` = `https://<host>/mcp/apps/crm`、用户 `status = 'active'`、客户端有效（第 9.3.4 节；撤销授权后已签发的 access token 最多 10 分钟内自然失效）→ Principal（`Channel = MCP`）。
3. scope 中间件按 `Mcp-Name` 查出能力 `crm.opportunity.win` 并检查 scope；不足时返回 HTTP 403 + `WWW-Authenticate`（第 10.5 节、第 10.9.4 节）。随后把工具名经快照中的映射表转换为能力 ID，交给 `registry.Invoke`。
4. `registry` 执行调用管道第 ①–⑦ 步（第 10.5 节）：绑定注册表快照 → 应用状态与 MCP 阶段 → scope 检查（防御性重复）→ 别名归一化与输入校验 → 能力级授权 → 限流 → 确认闸门（`win` 是 Risk 为 low 的流转，`write` 阶段下按第 10.6.2 节不需要人工确认；审批不是确认）。
5. 第 ⑧ 步调用 handler（`data` 提供的流转处理器）：开启事务，设置角色与会话变量、检查 `snapshot_no` 之后的**第一条业务语句为幂等占位**（第 7.5 节第 1b 步、第 10.7 节），然后执行写入管道其余步骤（第 7.5 节）。第 16 步发现需要审批 → 通过 `data.ApprovalStarter` 创建审批实例并加审批锁，本次调用不执行第 11–15 步（不改业务数据）→ 写 outbox → 第 18 步把幂等行置为 `done`。
6. 提交事务；`registry` 生成结果（`{"status": "pending_approval", …}`），异步写调用日志。
7. `mcpserver` 把结果编码为 `structuredContent` + 文本内容。
8. worker 的 outbox 分发器为每个匹配的订阅者生成任务（第 11.2 节）；通知任务通知审批人。

## 3.7 代码仓库结构

```
zeokeel/
├── cmd/zeokeel/                 main.go：子命令装配、依赖注入（含 internal/adapt 适配器、wire_*.go 按功能拆分）
├── CMakeLists.txt / cmake/     统一构建入口（ADR-449）：品牌生成、前后端并行编译、Go 测试分片、CI 检查/测试/发布包目标；本地与 CI 都经 CMake 调用
├── brands/                     品牌仓库目录（ADR-449；目前普通目录，后续可独立为私有仓库、经 -DZEOKEEL_BRANDS_DIR 在编译期引入）：每个品牌一个子目录（官方品牌 official/、后续 <brand-id>/），目录内只保留 brand.json（品牌事实 + i18n 界面文案）与 logo.svg、logo-dark.svg 两张权威源 logo；派生 logo-mark/icons/splash/扩展图标在编译期输出到 build/brand/<brand>/，不入库（OEM，见 brands/README.md）
├── internal/brand/             普通 Go 包（第 7 层品牌）：读取 CMake/品牌生成器从 brands/<brand>/brand.json 生成的 branddata.gen.go，导出 ID/Name/Role/SessionVar/Header/DSLKey/CopyFor 等；不 import 其他 internal 包
├── internal/                   见 3.2（31 个顶层包；含各包测试辅助 registrytest/storetest/schematest/imbottest/wxmptest 等）
├── migrations/platform/        平台库结构迁移（NNNN_name.up.sql，只增不改；embed.go 负责 embed）
├── dsl/
│   ├── schemas/                各 kind 的 JSON Schema（由 Go 类型生成，提交到仓库，TestCommittedSchemasUpToDate 校验）
│   └── templates/              内置应用模板（第 14.8 节：crm/、oa/、expense/、purchase/、asset/、itsm/、project/、recruit/、contract/、inventory/、visitor/、inspection/；含 template.yaml 与可选 samples/、screenshots/）
├── dict/                       jieba 词典与许可证
├── web/                        前端 pnpm 工作区（第 12 章：apps/console、apps/mobile、packages/*、scripts/*）
│   ├── packages/brand/         @zeokeel/brand：读取构建期生成的 brand.gen.json（来自 brands/<brand>/brand.json），导出 brand/brandCopy/brandIds（品牌派生标识）
│   └── scripts/build/          构建期共享 Vite 插件（品牌插件、gzip 预压缩、Service Worker 生成，@zeokeel/build，两 app 共用）
├── browser-extension/          浏览器扩展（第 20.6.5 节、ADR-194）：Go 包 browserext（embed.go 内存打包）+ src/ tests/ scripts/；icons/ 由构建期从品牌源派生（不入库）；dist/ 不入库
├── tools/                      独立 Go 命令：archcheck、versioncheck、routecheck、notices、dslschema（生成 schema）、brandgen（brands/<brand>/brand.json → internal/brand/branddata.gen.go 与前端 brand.gen.json）、brandassets（从两张源 logo 派生 logo/图标/启动图/扩展图标，输出到构建目录，ADR-448/449）、brandapply（按品牌源同步全仓品牌标识，OEM）、aieval（AI 助手评测）；tools/deps.go（//go:build tools）保留第 2 章登记但尚未接线的依赖；tools/internal/specmd 为规格 Markdown 解析共用
├── test/
│   ├── e2e/                    Go 端到端（fakellm/fakeserve/extsink 假服务 + 测试）+ playwright/（Playwright 独立 pnpm 包）
│   ├── conformance/            CEL Go/JS 一致性用例、MCP 合规用例
│   ├── fixtures/               跨语言共享夹具（通知链接 notification_links.json、AI 助手评测集 assistant/、应用示例等）
│   ├── assistant-eval/         AI 助手“新建应用”评测在线入口 run.sh（→ tools/aieval；第 14.4、17.4 节）
│   ├── pgtest/                 PostgreSQL 19 测试容器（testcontainers-go）辅助
│   ├── perf/                   性能造数/loadgen/k6/startup（第 15.12 节）
│   ├── fuzz/                   模糊测试（第 17.4 节夜间）
│   ├── chaos/                  混沌测试（第 17.4 节夜间，//go:build chaos）
│   └── fakemcp/                MCP 假服务端
├── deploy/                     Dockerfile（+ Dockerfile.dockerignore）、唯一 compose（compose/docker-compose.yaml：db/zeokeel/caddy 三服务，内联 initdb 与 caddy 反代配置）、config 示例（本地开发）、Prometheus 告警（prometheus/）、rootfs 构建（rootfs/，输出 sandbox.img）、连接器构建（connectors/）、发布脚本共用库（lib/）、测试（*_test.go，package deploy，ADR-420）与 testdata/；旧编排资产、overlay 与验收脚本已删除
├── docs/
│   ├── spec/                   规格（00–23 章，唯一权威）
│   ├── user/                   用户文档（admin/install/restore/business-user/sandbox-acceptance + ai/、app/、dev/）
│   ├── perf/                   性能结果记录（第 15.12 节）
│   └── releases/               发布说明（每个标签 docs/releases/<tag>.md，第 17.5 节，release.yml 校验）
├── .github/workflows/          ci.yml（触发与编排）调用按功能拆分的 check / security / test-go / test-web / build / e2e / fuzz / nightly.yml；release.yml（标签发布，ADR-514）
├── .gitignore                  （含备份/敏感目录/构建产物/密钥文件名；不要用 web/**/build/ 这类规则误伤源码）
├── brand.applied.json          主仓库当前已应用品牌身份（供 tools/brandapply 使用，不放进品牌目录）
├── ZeoKeel产品方案.md   产品方案（讲为什么做；docs/spec/00-README.md 引用）
├── CLAUDE.md                   开发约定
├── Makefile                    兼容薄包装（转发到 CMake 目标；构建/测试统一由 CMakeLists.txt + cmake/ 驱动）
├── go.mod / go.sum
├── LICENSE                     MIT
└── THIRD_PARTY_NOTICES         自动生成到 dist/THIRD_PARTY_NOTICES（make notices；不入库）
```

## 3.8 快照

快照是运行时一切行为的依据。一个应用的快照包含：

| 内容 | 来源 |
|---|---|
| DSL 资源（已校验、已转换为存储版本） | `dsl_version` |
| 物理模型 | `schema_snapshot` |
| 编译后的 CEL 程序（按表达式文本缓存） | expr |
| 对象的 JSON Schema（已编译的校验器） | schema |
| 每个角色的权限：功能权限表、行级谓词模板、字段权限 | authz |
| 能力集合（第 10 章） | registry |
| Open Workflow 文档（已解析） | workflow |

- "来源" 列中的组件在构建快照时把编译产物注册到快照中；`snapshot` 只按键保存，不 import 这些组件（第 3.3 节规则 3）。
- 快照不可变。DSL 发布或回填状态变化时，构建新快照（快照号 +1），原子替换（`atomic.Pointer`），并通过 `NOTIFY zeokeel_events`（`{"type":"snapshot_changed","app":…}`）通知其他实例。
- 每个请求在开始时取得快照引用，整个请求使用同一快照。
- 构建快照必须在 1 秒内完成（200 个对象的应用），否则视为性能缺陷。

## 3.9 环境（正式版与测试版，v2）

每个应用有一个正式环境（`prod`）与至多一个测试环境（`test`），完整规则见第 6.20 节。对架构的影响限于以下几处：

| 位置 | 规则 |
|---|---|
| `contract` | 新增 `type Env string`（`EnvProd = ""`、`EnvTest = "test"`；零值即正式版，向后兼容）；`Principal` 新增字段 `Env Env`。平台能力忽略 `Env`；应用能力按 `Env` 选择环境 |
| 入口（第 1 层） | HTTP：请求头 `ZeoKeel-Env: test`（第 10.11 节）；MCP：端点 `/mcp/apps/{app}/test`（第 10.10.2 节）；流程：取自流程实例所在环境；助手：默认正式版，只有 AI 示例数据显式使用测试版 |
| 存储定位器 | `(应用 key, env)` → `<sk>`（第 00 章），据此得到 schema 名与功能角色名；`app_<sk>_bi` 只存在于正式版 |
| 快照 | 按 `(应用 key, env)` 加载、保存、切换；NOTIFY 消息带 `"env":"test"`（缺省为正式版）；`platform.instance.loaded` 中测试环境的键为 `"<key>@test"` |
| 注册表 | 注册表快照 = 平台能力 + 每个 `(应用, env)` 的应用能力；`registry.PutApp` 增加 `env` 参数。测试环境只注册第 6.20.3 节允许的能力；同一能力 ID 在两个环境中各有一份 |
| worker | 任务带 `env`（`platform.job.env`，第 4.5.7 节）；处理器按 `env` 取快照与连接角色 |
