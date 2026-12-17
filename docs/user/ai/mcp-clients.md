# 接入 MCP 客户端（Claude、Cursor 等）

平台是 MCP 原生的：每个功能都是一个能力，同时以 MCP 工具暴露（第 1.1、10.1 节）。Agent 通过 MCP **代表某个用户**调用能力，权限与该用户在界面上的权限相同，并受 OAuth 授权范围（scope）进一步限制。

规格依据：第 9.3 节（OAuth）、第 10 章（能力与 MCP）。

## 1. 端点

| 端点 | 内容 |
|---|---|
| `https://<host>/mcp/platform` | 平台能力：我的信息、组织搜索、通知、应用列表、平台管理等 |
| `https://<host>/mcp/apps/{app}` | 某个应用的能力，例如 `https://zeokeel.example.com/mcp/apps/crm` |

`<host>` 即部署配置 `server.public_url`。每个端点是一个独立的 OAuth 资源，令牌只对申请时指定的端点有效（第 9.3.4、10.10.2 节）。

协议：MCP 2026-07-28，无状态 Streamable HTTP；同时接受 2025-11-25 及更早版本客户端的无状态请求（第 10.10.1 节）。主流客户端对新协议、URL 模式确认的实际支持情况以各客户端当前版本为准（第 19 章 Q11）；不支持时平台有降级方式（见第 4 节）。

## 2. 接入步骤

1. 确认应用已开放 MCP（应用的 `mcp.stage` 不是 `off`）、客户端策略允许，并且**管理员已为你授予该应用的按人 MCP 授权**（`mcp_grant`；无匹配授权时按 `off` 处理，且多重授权/部门继承取最严；外部服务使用 `ext:<server>` 授权）。见 [MCP 接入阶段](mcp-stage-disclosure.md) 与管理员的 MCP 授权说明。
2. 在客户端中添加一个**远程 MCP 服务器**（HTTP / Streamable HTTP 类型），地址填写应用端点。下面是常见客户端的写法，具体菜单与配置格式以客户端自己的文档为准：
   - **Claude（网页版 / 桌面版）**：在连接器（Connectors）设置中添加自定义连接器，填写端点 URL。
   - **Claude Code**：
     ```bash
     claude mcp add --transport http crm https://zeokeel.example.com/mcp/apps/crm
     ```
   - **Cursor**：在 `mcp.json` 中添加：
     ```json
     {"mcpServers": {"crm": {"url": "https://zeokeel.example.com/mcp/apps/crm"}}}
     ```
3. 客户端首次连接时收到 `401`，按响应中的 Protected Resource Metadata 自动发现平台的授权服务器，打开浏览器进行 OAuth 授权（见第 3 节）。
4. 授权完成后即可在对话中使用，例如 "查一下我负责的处于报价阶段的商机"。

## 3. OAuth 授权

平台同时是 OAuth 2.1 授权服务器和资源服务器（第 9.3 节）：

- 授权码 + PKCE（只接受 S256）。
- 客户端标识推荐使用 **Client ID Metadata Document（CIMD）**：`client_id` 是客户端发布的 HTTPS URL，平台自动拉取元数据，无需管理员预先登记。平台管理员可以用 CIMD 域名白名单限制可接入的客户端。
- 不支持 CIMD 的客户端，由平台管理员手工登记（`registered`）后使用。动态客户端注册（DCR）默认关闭。
- 授权请求必须带 `resource` 参数（端点 URL）；签发的 access token 只对该端点有效。

### 3.1 授权页

浏览器打开 `/consent/<id>`（第 9.3.6、12.4.1 节）。需要先登录平台，页面显示：

- 客户端名称、`client_id` 的域名、回调地址的主机名；
- 申请访问的端点和 scope 的中文说明；
- 如果客户端的回调地址全部是本机（`localhost`、`127.0.0.1`、`[::1]`），显示警告 "该客户端运行在本机，无法验证其发布者"。

点击 "同意" 后返回客户端。同一客户端、同一端点、scope 不扩大时不再重复询问。

### 3.2 scope

| scope | 含义 |
|---|---|
| `app:<key>:read` | 应用端点的查询类能力 |
| `app:<key>:write` | 应用端点的全部能力（下一行除外）；包含 read |
| `app:<key>:admin` | DSL、迁移、角色、回收站、BI 凭据、流程取消、审批重新指派；还需要用户是应用管理员；包含 write |
| `platform:read` | 平台端点的查询类能力 |
| `platform:write` | 平台端点的自助类操作：标记通知已读、撤销本人授权、重试或取消本人任务；包含 read |
| `platform:admin` | 平台端点的全部能力；还需要用户是平台管理员；包含 write |
| `offline_access` | 签发刷新令牌 |

（第 8.2 节）

- **scope 不赋予权限**：最终权限 = scope 与用户角色的交集。
- 建议先只授权 `read`。工具列表**不按 scope 裁剪**：只读令牌调用写工具时，平台返回 `403 insufficient_scope`，客户端据此引导你追加授权（step-up）（第 10.9.4 节）。
- 令牌有效期：access token 10 分钟；刷新令牌 30 天（闲置 7 天失效），每次刷新都轮换（第 9.3.5 节）。

## 4. 人工确认（确认页）

有些操作必须由你本人在平台的确认页上确认后才执行，Agent 无法代为确认（第 10.6 节、ADR-006）。

**何时需要确认**（满足任一条件）：

1. 能力本身要求确认（批量、导入导出、平台管理、DSL 发布等）；
2. 应用的 MCP 阶段为 `write_confirm`，且是写操作；
3. 经 MCP 执行删除，或风险为高及以上的操作；
4. 经 MCP 审批（`approval_decide`），且应用未关闭该确认。

**流程：**

1. Agent 调用工具后，平台冻结参数，创建一个 10 分钟内有效的确认。
2. 支持 URL 模式确认的客户端会提示你打开链接；不支持的客户端会在结果中给出链接 `https://<host>/confirm/<id>` 和提示 "请在浏览器中打开链接确认"。
3. 在浏览器中打开确认页（必须以**同一用户**登录）。页面显示：操作的中文名、所属应用、发起的客户端、风险、**冻结的参数**（按字段显示名）、影响预览（如 "将修改 37 条记录"）、过期倒计时。页面不显示 Agent 提供的任何说明文字。
4. 风险为严重的操作（如删除应用、修复漂移）需要先重新验证身份（5 分钟内）。
5. 点击 "确认执行" 或 "拒绝"。
6. Agent 取回结果：支持的客户端自动重试获得结果；否则 Agent 调用 `confirmation_get` 查询。

注意：

- 确认时以执行时的权限和应用版本为准；参数在新版本下不再合法时执行失败。
- 服务账号和自动化流程无法完成确认，调用需要确认的能力时返回 `confirmation_unavailable`。
- 平台的确认策略只依据能力本身的属性，**不依赖**客户端的 "始终允许" 设置或工具注解。

## 5. 常用工具

应用端点的工具名是能力 ID 去掉 `<app>.` 前缀、点换成下划线（第 10.2 节），例如：

| 工具 | 能力 |
|---|---|
| `opportunity_query` / `opportunity_get` / `opportunity_aggregate` | 查询、详情、聚合 |
| `opportunity_create` / `opportunity_update` | 新建、更新 |
| `opportunity_win` | 流转 "赢单" |
| `approval_list_tasks` / `approval_decide` | 我的审批待办、审批 |
| `catalog_search` / `catalog_describe` / `catalog_invoke` | 渐进式披露的目录工具 |
| `confirmation_get` | 查询确认结果 |

平台端点：`user_me`、`org_search`、`notification_list`、`app_list`、`confirmation_get`、`catalog_*` 等。

完整清单见 [能力清单](../dev/capabilities.md)。写操作建议带 `idempotency_key`，重试不会重复执行（第 10.7 节）。

## 6. 查看与撤销授权

"我的 → 我的授权"（`platform.consent.list` / `revoke`）列出你授权过的客户端。撤销后：

- 该客户端对该端点的全部刷新令牌立即吊销；
- 已签发的 access token **最多 10 分钟内**自然失效（平台不维护 access token 吊销列表，第 9.3.4 节）。

平台管理员可以吊销整个客户端，或用客户端策略限制它能访问的应用与最高阶段（见 [管理员手册](../admin.md#5-oauth-客户端与服务账号)）。

## 7. 服务账号（`client_credentials`）

定时任务、系统集成等没有人参与的场景，使用服务账号（第 9.5 节）：

1. 平台管理员创建 `service` 类型的 OAuth 客户端（推荐 `private_key_jwt`，也支持 `client_secret_basic`），并在应用中给对应的服务用户绑定角色。
2. 程序向 `/oauth/token` 请求令牌：`grant_type=client_credentials`，带 `resource`（要访问的端点 URL）和所需 `scope`。
3. 用 `Authorization: Bearer <token>` 调用该 MCP 端点。

服务账号不能登录界面、不能完成人工确认；需要确认的操作返回 `confirmation_unavailable`。注意：应用处于 `write_confirm` 阶段时，服务账号的所有写操作都需要确认，因而都会失败；处于 `write` 阶段时，删除与高风险操作仍然需要确认（第 10.6.2 节）。只给服务账号授予必要的角色。

## 8. 审计

Agent 的每次调用都记录调用日志；成功的调用记入审计，其中包含用户与客户端（`client_id`），可以区分是用户本人还是哪个 Agent 执行的（第 10.8 节）。
