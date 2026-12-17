# 管理员手册

本文面向平台管理员（拥有平台角色 `platform_admin` 的用户）与审计员（`auditor`）。界面入口为 "平台管理"（路由 `/admin/*`，第 12.2 节）。

界面上的每个操作都对应一个能力（第 10.13 节），因此同样的事情也可以由 Agent 通过 MCP 平台端点 `/mcp/platform` 完成（需要 `platform:admin` scope 且调用者是平台管理员，第 8.2、8.11 节）。

> **确认：** 平台管理类操作（用户、部门、用户组、角色、IdP、OAuth 客户端、设置）风险为高，执行前需要在确认页上确认；删除应用风险为严重，确认前还需要重新认证（第 10.1.2 节）。

## 1. 平台角色

| 角色 | 权限 |
|---|---|
| `platform_admin` | 平台管理的全部能力。**不会**自动获得任何应用的数据权限 |
| `auditor` | 只读查看平台审计和各应用审计；用量与计费只读 |
| `org_admin`（分级管理员） | 绑定时选择管理范围（部门，含下级），只能管理范围内的人员、部门、用户组，查看范围内人员的平台审计与部门用量；不获得应用数据权限 |
| `app_creator`（应用构建者） | 可以使用模板库与新建应用向导 |

（第 8.3 节）

- 在 "平台管理 → 平台角色" 中绑定或解绑（`platform.role.bind` / `unbind`）。成员可以是用户或用户组。
- **至少保留一个平台管理员：** 解绑、停用用户、移出用户组、删除用户组导致没有任何在用的平台管理员时，操作被拒绝（"不能移除最后一个平台管理员"）。
- 紧急情况（例如唯一的管理员忘记密码）用 CLI 恢复：`zeokeel user reset-password <用户名>`（见 [安装与部署](install.md#8-其他运维命令)）。

应用内的权限（应用管理员、业务角色）由各应用自己管理，见 [应用搭建：权限与数据范围](app/roles-permissions.md)。

## 2. 用户

"平台管理 → 用户"。

| 操作 | 能力 |
|---|---|
| 查看列表、详情 | `platform.user.list` / `get` |
| 新建、修改 | `platform.user.create` / `update` |
| 停用、启用 | `platform.user.disable` / `enable` |
| 重置密码 | `platform.user.reset_password` |
| 强制下线（删除该用户全部会话） | `platform.user.revoke_sessions` |

- 用户被停用时：删除其全部会话，吊销其全部刷新令牌；已签发的 access token 在约 60 秒内被拒绝（第 9.2、9.3.4 节）。
- 用户名 `system` 保留给内置服务用户，不能使用（第 00 章 "保留名"）。
- 服务账号的用户由 OAuth 客户端自动创建，不能登录界面，不能重置密码（第 9.5 节）。

**密码与登录规则**（第 9.2.1 节）：

- 密码最少 10 位，不得与用户名相同，不强制定期更换（`security.password_policy`）。
- 15 分钟内同一用户名登录失败 5 次后锁定 15 分钟。
- 用户可以在 "我的 → 安全设置" 中启用 TOTP 两步验证。

## 3. 部门与用户组

### 3.1 部门（组织架构）

"平台管理 → 部门"。部门是一棵树，支持上下级、兼职部门（第 1.4.1 节）。

| 操作 | 能力 |
|---|---|
| 查看组织树、搜索人员和部门 | `platform.org.tree` / `search`（所有登录用户可用，只返回 ID、显示名、部门、职务） |
| 新建、修改、移动、归档 | `platform.department.create` / `update` / `move` / `archive` |

部门、直属上级会被权限和审批使用：

- 数据范围 `subordinates`（下属负责的）、`department`（本部门及下级部门成员负责的）依赖汇报关系与部门树（第 8.5 节）。
- 审批人 `managerOf`（直属上级）、`departmentLeaderOf`（主部门负责人）依赖它们（第 5.8 节）。

### 3.2 用户组

用户组是跨部门的人员集合（第 1.4.1 节）。

| 操作 | 能力 |
|---|---|
| 查看 | `platform.group.list` / `get`（平台管理员，或任一应用的应用管理员，用于选择角色成员） |
| 新建、修改、删除、加减成员 | `platform.group.create` / `update` / `delete` / `add_member` / `remove_member` |

删除用户组后，各应用中引用该组的角色绑定不会自动删除，但因组已无成员而不再生效；应用管理员可在应用的 "角色成员" 中移除（第 8.3 节）。归档部门同理。

## 4. 身份源（IdP）

"平台管理 → 身份源"（`platform.idp.*`）。

| 类型 | 优先级 | 说明 |
|---|---|---|
| OIDC | P0 | Azure AD、Okta、Keycloak 等提供标准 OIDC 的 IdP |
| 企业微信 / 钉钉 / 飞书 | P1 | 扫码登录、在客户端内自动登录、待办推送到个人、通讯录同步（见 4.2） |
| LDAP / AD | P1 | 登录；另支持定时同步 |
| SAML | P2 | 尚未提供 |

（第 9.1 节）

### 4.1 OIDC 登录

- 用户首次通过 OIDC 登录时自动创建平台用户；可在 IdP 配置中改为 "仅允许已存在的用户"。
- **关联已有本地账号**（在 IdP 配置中指定）：
  - 按 `email` 关联：要求 ID Token（或 UserInfo）中 `email_verified = true`，否则不关联。
  - 按 `preferred_username` 关联：默认关闭，只应对用户名由企业统一分配的 IdP 开启。
  - 已关联过的身份始终按 `sub` 映射，不会重新关联。
- IdP 的客户端密钥加密存储（第 4.4 节）。

### 4.2 企业微信、钉钉、飞书

在 "新建身份源" 中选择 企业微信、钉钉 或 飞书，按表单填写（不需要写 JSON）：

1. 在厂商后台建一个企业内部 / 自建应用，把应用的 企业 ID（或 AppKey、App ID）、AgentId（企业微信必填；钉钉要发工作通知时填）和 应用 Secret 填到表单。企业微信要同步通讯录时另填 "通讯录同步" 的 Secret。
2. 保存后表单显示 **回调地址**（`<站点>/auth/im/<ID>/callback`），把它登记到厂商后台的授权回调地址；并按提示把站点域名设为可信域名 / 网页授权域名。
3. 登录方式：电脑上的 "扫码登录" 按钮，以及员工在企业微信 / 钉钉 / 飞书里打开链接时自动登录，可分别开关。工作台应用的首页直接填站点地址（手机为 `<站点>/m/`）即可。
4. 工作通知：开启后，审批待办、抄送、提到我的等通知（可选类别）会同时发到员工的企业微信 / 钉钉 / 飞书，点开即到对应单据；站内通知照常保留。
5. 组织同步：开启后以通讯录为准同步部门、人员、直属上级，可设置员工离职时自动把工作交接给直属上级。

首次接入请先用测试账号完成一次扫码登录、在客户端内打开、收到一条通知，再开放给全员。登录失败时登录页会提示原因（例如 "这个账号还不能登录本系统"，表示此人不在企业通讯录或未开通）。

（第 9.1.2、9.2.5 节）

### 4.3 组织同步（P1）

- 企业微信、钉钉、飞书通过通讯录 API 同步部门和人员；LDAP 按 base DN 与过滤条件同步，部门由 OU 映射。
- 以外部系统为准；平台中手工创建的部门和人员不受影响；外部删除的用户在平台中被停用（不删除）。
- 默认每天 02:00 同步，也可手工触发（`platform.idp.sync`）；每次同步记录差异报告。

（第 9.4 节）

## 5. OAuth 客户端与服务账号

"平台管理 → OAuth 客户端"（`platform.oauth.client.*`）。

### 5.1 客户端类型

| kind | 登记方式 | 用途 |
|---|---|---|
| `first_party` | 内置 | `web-console`（平台前端内部使用） |
| `cimd` | 自动 | MCP 客户端以 HTTPS URL 作为 `client_id`（Client ID Metadata Document），平台拉取其元数据，无需预先登记 |
| `registered` | 管理员手工登记 | 需要预先登记的 MCP 客户端 |
| `service` | 管理员登记 | 服务账号：定时任务、系统集成 |

（第 9.3.3 节）

- **CIMD 域名白名单：** 平台设置 `oauth.cimd_allowed_domains`，默认为空（允许全部）。填写后，不在白名单中的 CIMD 客户端被拒绝授权。
- 动态客户端注册（`/oauth/register`，P1）默认关闭，已被 MCP 弃用，仅为兼容旧客户端保留。

### 5.2 服务账号

1. 新建 `service` 类型客户端，选择认证方式：
   - `private_key_jwt`（推荐）：登记客户端的 JWKS；
   - `client_secret_basic`：平台生成 `client_secret`，**只在创建时显示一次**。
2. 平台自动创建对应的服务用户（不能登录界面）。
3. 在需要访问的应用中，把服务用户绑定到合适的角色。服务账号的权限 = 它在各应用中被绑定的角色。
4. 服务程序用 `client_credentials` 向 `/oauth/token` 申请令牌（带 `resource` 参数指定 MCP 端点），见 [接入 AI：服务账号](ai/mcp-clients.md#7-服务账号client_credentials)。

服务账号不能完成人工确认和重新认证：调用需要确认的能力时返回 `confirmation_unavailable`（第 9.5 节）。

### 5.3 吊销

`platform.oauth.client.revoke`：吊销客户端的全部刷新令牌；已签发的 access token 最多 10 分钟内自然失效（第 9.3.4 节）。

### 5.4 客户端策略

可以限制某个客户端能访问哪些应用、最高到哪个 MCP 接入阶段（`platform.oauth.client.policy.get` / `update`，存于平台设置 `mcp.client_policy`，第 10.9.3 节）：

```json
{"https://agent.example.com/client.json": {"apps": ["crm", "oa"], "maxStage": "readonly"}}
```

- `maxStage` 必填：`off` / `readonly` / `write_confirm` / `write`。
- `apps` 省略表示全部应用；给出时，不在列表中的应用对该客户端视为 `off`。
- 没有条目的客户端不受限制。
- 实际阶段 = min(应用的 `mcp.stage`, 客户端策略的 `maxStage`, 该用户所有匹配的 MCP 访问限制中最严的一条)。**MCP 访问限制只用于收紧**（ADR-198、ADR-233）：没有任何匹配的限制时不收紧，按应用开放度与客户端策略取值；要禁止某人、某部门经 MCP（及 API 令牌、CLI、个人助理）访问某应用，显式设置一条 `off` 或 `readonly` 限制。应用的开放度由应用负责人在 DSL 中设定（ADR-234），平台管理员可用针对全部应用的限制封顶，对之后新建的应用同样生效。
- 访问限制在 "平台管理 → MCP" 中维护（`platform.mcp.grant.set`）；分级管理员只能为管辖范围内的人员设置，且不能修改或删除平台管理员设置的限制。

## 6. 平台设置

"平台管理 → 平台设置"（`platform.settings.get` / `update`）。运行时修改，立即生效。

| 设置 | 说明 | 依据 |
|---|---|---|
| 站点名称、Logo | | 第 1.4.1 节 |
| 会话超时 `security.session_idle_timeout` / `security.session_absolute_timeout` | 默认闲置 8 小时、绝对 7 天；覆盖配置文件中的默认值 | 第 9.2 节 |
| 密码策略 `security.password_policy` | | 第 9.2.1 节 |
| 附件 MIME 白名单 `files.mime_allowlist` | 覆盖配置文件中的默认值 | 第 13.1.3 节 |
| CIMD 域名白名单 `oauth.cimd_allowed_domains` | 默认空 = 允许全部 | 第 9.3.3 节 |
| MCP 客户端策略 `mcp.client_policy` | 见 5.4 | 第 10.9.3 节 |
| 额度与频率 `quota.export_rows_per_day`、`quota.bulk_max`、`ratelimit.read_rps`、`ratelimit.write_rps` | 见下表 | 第 8.12 节 |
| 审计保留天数 `audit.retention_days` | 默认 365 | 第 10.8 节 |
| 通知渠道（P1） | 企业微信、钉钉、飞书机器人 Webhook | 第 1.4.1 节 |
| AI 配置助手模型参数 `assistant.*` | 见 [AI 配置助手](ai/assistant.md) | 第 14.2 节 |
| 只读项 `deployment_id`、`dsl.api_group`、`pg.last_major_version` | 不能修改 | 第 15.1.2、15.4 节 |

额度默认值（第 8.12 节）：

| 额度 | 默认值 |
|---|---|
| 单次查询最大行数 | 200（固定） |
| 导出 | 每人每天 100,000 行（可按角色覆盖） |
| 批量操作 | 单次 10,000 条 |
| 调用频率 | 每用户每客户端：读 20 次/秒，写 5 次/秒，突发 2 倍 |

以下设置**只能**由部署者在配置文件中修改，界面不提供：队列并发、`history.mask_sensitive`、`assistant.enabled`、内置定时任务时区 `server.timezone`、KEK（第 15.1.2 节）。

## 7. 应用管理

"平台管理 → 应用"（`platform.app.*`）。

| 操作 | 能力 | 说明 |
|---|---|---|
| 新建 | `platform.app.create` | 空白应用，或选择内置模板（`crm`、`oa`），见 [模板使用](app/templates.md) |
| 停用、启用 | `platform.app.disable` / `enable` | 停用后该应用的全部调用返回 `unavailable` |
| 导出、导入 | `platform.app.export` / `import` | DSL + 数据 + 附件 |
| 删除 | `platform.app.delete` | 严重风险：需要确认并重新认证 |

- 应用 key 规则：`^[a-z][a-z0-9]{1,23}$`，创建后不可修改；不能使用 `platform` `zeokeel` `public` `pg` `sys` `app` `admin` `sql` `bi`（第 00 章）。
- 创建者自动成为该应用的应用负责人（应用内置角色分为应用负责人、应用开发者、业务管理员，见 [权限与数据范围](app/roles-permissions.md)）。
- 应用没有负责人时，平台管理员可在应用列表中 "接管应用"（需要确认并重新认证）。
- 新建是后台任务；失败后可在 "平台任务" 中重试，或直接删除该应用（第 6.19 节）。

## 8. 审计

"平台管理 → 审计查询"（`platform.audit.query`），平台管理员与审计员可用。

- 可以按人、按客户端、按应用、按记录查询（第 1.4.1 节）。不带应用时查询平台审计；指定应用时查询该应用的审计。
- **审计只记录成功的调用**。被拒绝、校验失败、需要确认、执行出错的调用只记入调用日志（保留 30 天）（第 10.8 节）。
- 审计中同时记录用户与客户端（`user_id`、`client_id`），以及调用通道（界面、MCP、流程、AI 助手），可以区分用户本人与 Agent 的操作。
- 参数中的敏感字段值、密码、密钥、文件内容记为 `***`。
- 读取敏感字段（DSL 中 `x-zeokeel-sensitive: true`）会产生字段级审计；附件下载也会记审计（第 13.1.4 节）。
- 默认保留 365 天，按月清理（`audit.retention_days`）。

## 9. 平台任务

"平台管理 → 平台任务"（`platform.job.list` / `get` / `retry` / `cancel`）。

- 平台管理员可查看全部任务；普通用户在 "我的 → 我的任务" 中查看自己提交的任务（第 8.11 节）。
- 导入、导出、批量操作、应用创建、迁移等都以任务执行，可查看进度、重试、取消。

## 10. 系统状态与监控

"平台管理 → 系统状态"（`/admin/system`，`platform.system.status`）：版本、各实例心跳、数据库版本、队列积压、应用数量，以及三张健康卡：

| 健康卡 | 看什么 | 有问题时去哪里 |
|---|---|---|
| 助理任务 | 执行中、等员工处理、近 24 小时卡住（阻塞）/ 失败 / 完成的助理任务数；卡住超过 20 个显示 "需要关注"，模型未启用或未配置显示 "未启用" | "平台管理 → AI 助理"（`/admin/assistant`）就绪清单；模型不可用时去 "AI 模型"（`/admin/ai`） |
| 用量与计费 | 计费方式（只记录用量 / 超预算拦截）；开启拦截但缺组织预算或当前模型价目时显示 "需要关注" 并写明原因（被拒绝的次数看告警 `ZeoKeelBudgetRejectionSpike`） | "用量与计费"（`/admin/billing`），按 "预算" 页签调整额度 |
| 运行环境（助理电脑） | 是否启用（未启用时写明原因）、使用中的会话数、近 15 分钟启动失败数（> 0 显示 "需要关注"） | "运行环境"（`/admin/runtime`），技术原因在 "技术详情" 中 |

配合运维侧：

- `/healthz`、`/readyz` 健康检查端点（第 15.9 节）；实例超过 60 秒未上报心跳视为失联。
- Prometheus 指标（第 15.7 节）与发布包中的告警规则 `deploy/prometheus/zeokeel-alerts.yaml`（第 15.8 节；Helm 的 PrometheusRule 是同一份）。

与个人助理相关的指标与告警：

| 指标 | 含义 |
|---|---|
| `zeokeel_agent_tasks{state}` | 各状态的助理任务数（只统计未结束的任务；"阻塞" 只计近 24 小时进入阻塞的） |
| `zeokeel_agent_turn_duration_seconds{outcome}` | 助理每一轮（一次模型调用及其工具调用）的耗时 |
| `zeokeel_budget_rejections_total{reason}` | 因预算被拒绝的模型调用次数，`reason` 为用户日限额 / 用户月额度 / 部门 / 组织 / 缺价目 |
| `zeokeel_sandbox_runtimes_active{state}` | 助理电脑运行环境数（创建中、运行中、重置中、近 15 分钟失败） |
| `zeokeel_sandbox_exec_duration_seconds{outcome}` | 助理电脑里每条命令的执行耗时 |
| `zeokeel_sandbox_egress_bytes_total{direction}` | 助理电脑经平台代理出网的字节数 |

| 告警 | 业务含义 | 处置 |
|---|---|---|
| `ZeoKeelAgentTasksBlocked` / `ZeoKeelAgentBlockedSurge`（助理任务阻塞多 / 激增） | 很多员工的助理任务卡住了（等待超时、执行中断），员工交代的事没做完 | 打开 `/admin/assistant` 看就绪清单是否有失败项（模型、运行环境）；看日志中的模型错误；员工可在任务卡上点 "继续" |
| `ZeoKeelBudgetRejectionSpike`（预算拒绝激增） | 开启计费拦截后，短时间内大量调用因预算用完或缺价目被拒绝，员工用不了助理 | 打开 `/admin/billing`：检查组织、部门、个人预算与模型价目；临时可关闭拦截（只计量） |
| `ZeoKeelSandboxRuntimeFailed`（运行环境失败） | 助理电脑无法创建或运行，员工让助理执行命令会失败 | 打开 `/admin/runtime` 看 "技术详情"；在服务器上执行 `zeokeel runtime doctor`，按提示处理 |

## 11. 通知

- 站内通知：用户在 "通知" 中查看并标记已读（`platform.notification.list` / `mark_read`）。
- 邮件通知：审批、@提及、自动化产生的通知同时发邮件，需要在配置文件 `mail` 中配置 SMTP（第 15.1.2 节）。
- 平台管理员可以发送通知（`platform.notification.send`，可发给用户或某应用角色的成员）。

## 12. AI 助理：启用与概览

"平台管理 → AI 助理"（`/admin/assistant`）汇总员工开始使用个人助理前需要准备的事项（就绪清单）：AI 模型、用量与计费、运行环境（助理电脑）、浏览器插件、Skill。每项显示 "已就绪 / 可选 / 需要处理"，点进去即到对应页面；技术原因只在 "技术详情" 中显示。

- **最少只需要配置 AI 模型**（`/admin/ai`）：员工即可在工作台与助理对话、让助理查询和操作自己有权限的应用。助理电脑和浏览器插件都是可选能力。
- **用量与计费**（`/admin/billing`）：默认只记录用量、不拦截。需要控制花费时设置组织 / 部门 / 个人预算和模型价目，再开启拦截。员工在 "我的 → 用量"（`/me/usage`）查看自己的用量。
- **暂停某个员工的助理**：在 "AI 助理" 页的暂停名单中添加（分级管理员只能暂停管辖范围内的员工）；被暂停的员工发消息时会看到 "管理员已暂停你的 AI 助理"。
- **数据可见性**：员工与助理的对话、工作区文件只有员工本人能看，平台不提供管理员查看对话的界面；助理调用应用能力照常记入审计（调用通道为 "助理"），助理电脑出网按主机记录，浏览器动作记入审计。为排查问题，平台管理员可查看任务的执行记录。

### 12.1 联网搜索与网页读取

"平台管理 → AI 模型"（`/admin/ai`）页面底部的 **联网搜索与网页读取** 卡片：

- **联网搜索**（默认关闭）：选择搜索服务并填写地址与 API Key，点 **测试搜索** 确认能搜到结果后保存。支持：
  - **SearXNG**（自建开源元搜索，企业内网首选）：地址如 `http://searxng.intra:8080`，不需要 API Key；需要在 SearXNG 的 `settings.yml` 的 `search.formats` 中加入 `json`。
  - **Bing 搜索**、**Brave 搜索**、**Tavily**、**博查 AI 搜索**：填写对应服务的 API Key；地址留空使用官方地址，也可以填企业的代理或网关地址。
  - **自定义接口**：企业已有搜索接口时，填写 URL 模板（`{query}`、`{count}`、`{language}`、`{region}` 占位符）、请求头（可用 `{apiKey}`）、POST 请求体模板，以及结果数组路径和标题 / 链接 / 摘要 / 发布时间字段（点分路径，如 `data.items`）。
  - API Key 加密保存，页面只显示 "已设置"，不会再显示原文；可以替换或清除。
  - 默认返回条数（1–10）、语言 / 地区、超时可调。没有开启或配置不完整时，员工的助理不会搜索，也不会提到搜索。
- **网页读取**（默认开启）：助理可以读取员工给出或搜索到的网址。**不限制地址**——助理可以读取平台服务器能访问到的任何网址，包括内网系统和没有登录保护的内部接口（这是按 "内网不设防" 做出的产品决定）。不接受时在这里一键关闭。可调读取超时（默认 20 秒）与网页大小上限（默认 5 MB）。
- **代理**：联网请求由平台服务器发出，按部署时配置的 `HTTP_PROXY` / `HTTPS_PROXY` 出网；需要直连的内网地址写进 `NO_PROXY`。
- **用量与审计**：每次搜索在 "用量与计费" 中记为用途 "联网搜索（次）"（费用为 0，搜索服务的费用由贵司与服务商结算），可按用途筛选；每次搜索与网页读取都写入审计（记录搜索词或网址、结果条数或状态码，不记录网页正文）。
- **安全**：搜索结果和网页内容按外部资料处理，助理读过之后的写操作会请员工确认。

**试点建议：** 首期试点只开 "助理 + 应用"。助理电脑与浏览器插件在完成一次真实环境验收（compose / Kubernetes 实际部署并跑通 `zeokeel runtime doctor` 与隔离检查，以及真实 Chrome / Edge 插件端到端）并经非作者安全评审后再对试点员工开放。

## 13. 助理电脑（用户隔离运行时）

助理电脑让助理为员工执行命令、运行脚本、处理文件：每个对话一个隔离的运行环境（默认 8 小时，空闲到期自动回收），员工的个人工作区跨会话保留。**默认关闭**；关闭时平台的部署形态与要求完全不变（第 15.3.3 节）。

### 13.1 前置条件

| 项目 | 要求 |
|---|---|
| 操作系统 | Linux，内核支持 user namespace、cgroup v2。Windows 容器、macOS Docker Desktop 不支持（助理会退回 "只对话 + 调用应用" 模式，不影响其他功能） |
| 镜像 | 使用 sandbox 镜像变体（`zeokeel:<版本>-sandbox`，`deploy/Dockerfile --target sandbox` 构建：以 root 启动，内含 iproute2、nftables 与 `/etc/subuid`）。默认镜像以 nonroot 运行，不能启用 |
| 容器权限 | `cap_add: [SYS_ADMIN, MKNOD, SETUID, SETGID, CHOWN, DAC_OVERRIDE, FOWNER, FSETID, KILL, NET_ADMIN]`；`seccomp=unconfined`、`apparmor=unconfined`；`cgroup: private`。**禁止 `--privileged`** |
| uid 区间 | `/etc/subuid` 与 `/etc/subgid` 覆盖 `runtime.uid_range`（默认 `100000-165535`），如 `zeokeel:100000:65536`（sandbox 镜像已内置 `root:100000:65536`） |
| 工作区卷 | `runtime.users_dir`（默认 `/var/lib/zeokeel/users`）挂持久卷，并纳入备份；从 `/` 到该目录的每一级父目录都要允许其他用户进入（0755 / 0711） |
| 基础镜像（rootfs） | 平台发布物 `zeokeel-rootfs-<日期>.tar` + `.sha256`，离线导入，见 13.2 |
| 磁盘 | 按每人 2 GB 工作区估算（500 人约 1 TB，含冗余约 2 TB）；每人上限默认 2 GB。默认（`runtime.disk.mode: auto`）在宿主装有 e2fsprogs 且能使用 loop 设备时为**硬限制**：每人一个磁盘镜像（`users_dir/.disks/<用户>.img`，稀疏文件，只占实际用量），员工在助理电脑里 `df` 看到的就是自己的上限，写满提示「工作区已满」；否则退回软限制（平台定期测量，满时拒绝新命令）。容器部署：sandbox 镜像已带 e2fsprogs，compose 叠加文件已放行 loop 设备（`device_cgroup_rules: ['b 7:* rmw', 'c 10:237 rmw']`、映射 `/dev/loop-control`；宿主缺该设备时先 `sudo modprobe loop`，否则容器无法启动）；Kubernetes 没有对应设置，默认为软限制，要启用硬限制需部署设备插件并设置 `runtime.sandbox.diskImage.deviceResource`（ADR-298）；`users_dir` 不能在多台服务器间共享（共享时请设 `runtime.disk.mode: measure`） |

### 13.2 启用步骤

1. **准备镜像与编排：**
   - compose：`docker compose -f docker-compose.yaml -f docker-compose.sandbox.yaml up -d zeokeel`（叠加文件 `deploy/compose/docker-compose.sandbox.yaml` 已包含上表的权限、users 卷与 `ZEOKEEL_RUNTIME__ENABLED=true`；镜像名用 `.env` 中的 `ZEOKEEL_SANDBOX_IMAGE` 指定）。
   - Helm：`--set runtime.sandbox.enabled=true`，`runtime.sandbox.usersClaim` 指定工作区 PVC（留空为 emptyDir，Pod 重建后工作区丢失，仅适合试用）。需要 Kubernetes ≥ 1.30（AppArmor 字段）。
   - 二进制 + systemd：以 root 运行，安装 `ip`、`nft`，配置 `/etc/subuid`、`/etc/subgid`。
2. **导入基础镜像（不需要 docker，不需要外网）：**
   ```bash
   sudo zeokeel runtime rootfs import zeokeel-rootfs-20261215.tar --config /etc/zeokeel/zeokeel.yaml
   sudo zeokeel runtime rootfs list --config /etc/zeokeel/zeokeel.yaml
   ```
   只有一个镜像且 `runtime.base_image` 为空时自动使用；导入多个时按提示把要用的写入 `runtime.base_image`。rootfs 由发布方用 `deploy/rootfs/build-rootfs.sh` 构建（官方 Debian + Python + Node，来源与校验和锁定；见 `deploy/rootfs/README.md`）。需要额外的系统软件时让发布方用 `ROOTFS_EXTRA_PACKAGES` 构建新的发布物。
3. **配置**（`/etc/zeokeel/zeokeel.yaml`）：
   ```yaml
   runtime:
     enabled: true
     uid_range: "100000-165535"
     egress:
       network: auto              # 每会话独立网段 + 强制经平台代理；off = 只注入代理变量
       subnet: 10.200.0.0/16      # 会话网段（IPv4，前缀长度 16–24）
       port_range: "20000-29999"  # 宿主代理端口池，每个会话占 2 个
   ```
4. **自检：** `zeokeel runtime doctor --config /etc/zeokeel/zeokeel.yaml`（compose 用 `docker compose ... run --rm zeokeel runtime doctor --config /etc/zeokeel/zeokeel.yaml`）。全部无 `[ERROR]` 后重启 `zeokeel serve`。
5. 在 `/admin/runtime` 确认状态为 "可以使用"，再用一个测试账号让助理执行 `python3 --version` 验证。
6. **上线验收（首次开启前必做）：** 由非作者验收人按 [助理电脑上线验收](sandbox-acceptance.md) 运行 `deploy/acceptance/sandbox-compose.sh`（或 `sandbox-kind.sh`）并在助理对话里执行逃逸负向用例，签字表登记 PASS 后才对试点员工开放（ADR-298）。

**同一台机器跑多个实例**（例如试用环境与正式环境）：每个实例必须配置互不重叠的 `runtime.egress.subnet` 与 `runtime.egress.port_range`（例如试用 `10.200.0.0/16` + `20000-29999`，正式 `10.201.0.0/16` + `30000-39999`），否则后启动的实例会因 "地址已被占用" 无法为员工创建运行环境。会话网段也不要与公司内网实际使用的网段重叠——助理将无法访问该网段内的内部系统。

### 13.3 `zeokeel runtime doctor` 检查项

| 检查 | 含义 | 失败时的处置 |
|---|---|---|
| `runtime` / `dev-mode` | 是否已启用；`ZEOKEEL_DEV=1` 开发降级提示 | 生产环境去掉 `ZEOKEEL_DEV` |
| `config` | 运行时配置合法 | 按提示修改配置 |
| `userns`、`staging-mounts` 等环境探测 | 内核 user namespace、暂存挂载可用 | 使用 sandbox 镜像与上述容器权限 |
| `cgroup` | cgroup v2 可委派，资源限额可强制 | 以 root 启动，compose 用 `cgroup: private`，宿主启用 cgroup v2 |
| `image` | 是否以 root 运行（sandbox 镜像） | 改用 sandbox 镜像 / 叠加文件 / Helm 开关 |
| `apparmor` | AppArmor 是否拦截挂载 | `apparmor=unconfined`（Helm 已设置 `appArmorProfile: Unconfined`） |
| `users-traverse` | 工作区目录各级父目录可被沙箱用户进入 | 把父目录权限改为 0755 或 0711 |
| `base-image`、`base-image-tools` | 已导入基础镜像且包含 bash、python3、node、zeokeel-call | `zeokeel runtime rootfs import` 导入平台发布的 rootfs |
| `subuid` | `/etc/subuid`、`/etc/subgid` 覆盖 uid 区间 | 加入 `zeokeel:100000:65536` 一类条目，或调整 `runtime.uid_range` |
| `capabilities` | 容器 capability 齐全 | 按 13.1 的 `cap_add` 补齐 |
| `egress`、`egress-proxy` | 出网代理配置与本机端口可用 | 修正 `runtime.egress.*` |
| `egress-network` | 强制出网所需的 `NET_ADMIN` 与 `ip` / `nft` | 补 `NET_ADMIN` 并使用 sandbox 镜像；或设 `network: off`（只注入代理变量，不能保证所有出网都经平台记录） |
| `disk` | 磁盘配额是硬限制（每人磁盘镜像）还是软限制 | 软限制时按提示安装 e2fsprogs、放行 loop 设备；或接受软限制（显式设 `runtime.disk.mode: measure`） |
| `egress-subnet` | 会话网段是否已被本机网卡占用、端口池是否被其他程序占用 | 网段冲突：改 `runtime.egress.subnet` 为未被使用的网段；端口冲突：改 `runtime.egress.port_range`；同机多实例为每个实例分配不同的网段与端口池 |

### 13.4 日常运维

- 到期回收、空间回收、出网记录清理由 `zeokeel serve` 每 5 分钟自动执行，无需外部定时任务。
- `/admin/runtime`：使用概况、每个运行环境的磁盘用量；可停止或重置某个运行环境（员工工作区不受影响）。
- 出网：助理电脑访问外部地址完全开放但一律经平台代理并按主机记录（保留 180 天）；访问本机、云元数据、平台数据库与其他员工的运行环境一律拒绝。
- 资源：员工在助理电脑里看到的 CPU 核数、内存与磁盘大小就是分配给他的配额（`nproc`、`free`、`df`），编译、`npm install` 等会按配额决定并发，不会因为看到整台服务器而被内存上限杀掉。
- 磁盘镜像：从软限制切换到硬限制后，员工已有的工作区会在下次使用时自动迁入镜像；迁移失败（例如原数据已超过上限）时保持原样继续按软限制使用，执行结果中会提示原因，数据不会丢失。调大上限立即生效；调小只在员工没有命令执行且用量允许时生效。
- 备份：工作区与磁盘镜像（`users_dir/.disks/`）属于员工数据。image 模式下镜像在线复制可能不一致，按 [备份与恢复演练](restore.md) 第 3 节在低峰期停服后备份，或使用文件系统快照。
- 回退：把 `runtime.enabled` 改回 `false` 并重启即可；工作区数据保留。

## 14. 浏览器插件

员工安装平台提供的浏览器插件并与自己的账号配对后，助理可以在员工的浏览器里打开网页、读取页面、执行操作（使用员工自己的登录状态）。

- **总开关：** "平台管理 → 浏览器插件"（`/admin/browser`），默认开启；关闭后立即断开全部插件连接，员工无法再配对，助理也不再使用浏览器。同页显示全员已连接的设备、在线状态与最近在线时间；浏览器动作记入审计。
- **员工安装（Chrome / Edge）：** 员工在 "我的 → 浏览器"（`/me/browser`）下载插件包（平台地址 `/browser/extension.zip`），解压后在浏览器扩展页打开 "开发者模式" → "加载已解压的扩展程序" 选择解压目录。页面上有图文步骤。
- **配对：** 在 `/me/browser` 点 "连接这台浏览器"，页面生成 10 分钟有效的连接码；插件图标出现提示，员工点开插件确认 "将这台浏览器连接到 <平台>" 即完成（也可以在插件里手动输入平台地址与连接码）。配对长期有效，可在 `/me/browser` 随时断开。
- **安全：** 平台必须使用 HTTPS（`wss://`）。助理在网页上提交、付款等非幂等操作前会请员工逐次确认；员工可以按网站授权。
- **多实例：** 不需要会话粘滞。连接码、在线设备、待确认请求都保存在数据库，任一实例生成的连接码可在任一实例兑换；插件连在哪个实例，助理在别的实例上发起的网页操作会转给该实例执行（约 0.5 秒内领取）。负载均衡只需允许 `/browser/bridge` 的 WebSocket 升级。实例异常退出后，其承接的连接最多 90 秒后显示为离线，插件会自动重连到其他实例。"浏览器活动" 时间线仍按实例记录（只显示当前实例上的近期活动）；完整记录以审计为准。
- **助理首次操作某个网站：** 助理在对话里弹 "助理想在 <网站> 上操作你的浏览器，需要你允许" 卡片并发通知，最多等员工 8 小时；允许后同一任务内不再询问。提交、修改类网络请求仍需员工在浏览器里逐条确认（20 秒内）。
- **暂不支持：** 通过组策略统一推送、签名 `.crx` 安装与自动更新（后续版本提供）。
