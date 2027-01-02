# 管理员手册

本文面向平台管理员（拥有平台角色 `platform_admin` 的用户）与审计员（`auditor`）。界面入口为 "平台管理"（路由 `/admin/*`，第 12.2 节）。

平台管理员维护的是全公司共用的底座：人员与组织、平台角色、身份源、平台设置与审计。业务应用里的权限由各应用的应用管理员管理；每位员工的助理以员工本人身份办事，权限从这里的组织与角色算出来，管理员不需要也不能给助理单独授权（第 1.1.3、1.1.4 节）。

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
- **平台本地管理员不能停用：** 设了本地密码的平台管理员不能被停用，组织同步也不会停用他们（同步报告里会记一条错误）。确实要停用时，先在 "平台角色" 撤销他的平台管理员角色。
- 紧急情况（例如唯一的管理员忘记密码）用 CLI 恢复：`zeokeel user reset-password <用户名>`（见 [安装与部署](install.md#8-常用运维命令)）。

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
- 用户可以在 "我的 → 安全设置" 中启用 TOTP 两步验证。同一个动态码只能用一次，用过后要等下一个动态码（最长 30 秒）。

## 3. 部门与用户组

组织是权限和审批的输入（第 1.1.4 节）：

| 概念 | 在哪里维护 | 被谁使用 |
|---|---|---|
| 主部门、兼职部门 | 平台管理 → 用户（编辑） | 数据范围 "本部门"、审批人 "部门负责人" 默认按主部门 |
| 直属上级 | 平台管理 → 用户（编辑） | 数据范围 "下属"、审批人 "直属上级" |
| 部门负责人、分管领导 | 平台管理 → 部门（编辑） | 审批人 "部门负责人"、"逐级审批"（可含分管领导） |
| 岗位、职级 | 平台管理 → 岗位与职级 | 审批人 "按岗位"、"逐级审批到某职级" |
| 用户组 | 平台管理 → 用户组 | 整组授予平台角色或应用角色 |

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

分级管理员只能管理归属在自己范围内、且没有绑定平台角色的用户组；往组里加人时只能加自己可以管理的人员，不能加自己、平台管理员或同级、上级的分级管理员（应用可能把角色授予这个组，加人就等于授予应用角色）；移出成员时只能移出自己范围内的人员。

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

接入步骤（"登录方式 → 添加单点登录或 LDAP"，类型选 OIDC）：

1. 填写签发方地址（issuer，必须是 https）、客户端 ID 和客户端密钥，保存。
2. 保存后弹窗会重新打开并显示 **回调地址**（`<站点>/auth/oidc/<身份源 ID>/callback`），把它登记到 IdP 应用的重定向 URI（redirect_uri），必须完全一致。
3. IdP 的证书由企业内部 CA 签发时，把 CA 证书（PEM）粘贴到 "内部 CA 证书"；不填且证书不受信任时，员工点登录会看到 "暂时连不上公司统一登录"。
4. 用测试账号登录一次，确认能进入平台、姓名和邮箱正确，再开放给全员。

- 用户首次通过 OIDC 登录时自动创建平台用户；可打开 "仅允许已存在的用户"。用户名优先取 IdP 的 `preferred_username`，没有时取已验证邮箱的 `@` 前部分；也可以在 "声明映射" 里改用其他声明。
- 重新认证（高风险操作的确认、绑定通行密钥）会跳到 IdP 重新登录，并要求 ID Token 返回 `auth_time`。有些 IdP（例如 dex）不返回，这时确认页会提示改用通行密钥：员工在刚登录后到 "个人设置 → 安全" 注册一个通行密钥即可。
- **关联已有本地账号**（在 IdP 配置中指定）：
  - 按 `email` 关联：要求 ID Token（或 UserInfo）中 `email_verified = true`，否则不关联。
  - 按 `preferred_username` 关联：默认关闭，只应对用户名由企业统一分配的 IdP 开启。
  - 已关联过的身份始终按 `sub` 映射，不会重新关联。
- IdP 的客户端密钥加密存储（第 4.4 节）。
- LDAP 身份源同样可以粘贴内部 CA 证书（用于 `ldaps://` 与 StartTLS），并设置按邮箱 / 用户名关联已有账号。
- 启用 LDAP 身份源后，登录页的账号密码表单上方会出现 "账号类型"（目录账号 / 平台账号），默认目录账号；关闭账号密码登录后只保留目录账号。
- **关闭账号密码登录后，平台管理员仍可登录**：登录页下方有 "平台管理员登录"（也可直接打开 `/login?admin=1`），平台管理员用本地账号密码登录，其他员工用这个入口会被拒绝。关闭前至少要有一位设了本地密码的平台管理员（单点登录建出来的管理员没有本地密码，可在 "用户" 页给他 **重置密码**）；否则登录方式页会说明不能关闭。
- 已注册通行密钥的员工在手机端确认页也可以 "用通行密钥验证"，IdP 不返回 `auth_time` 时用它完成重新认证。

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
| 会话超时 `security.session_idle_timeout` / `security.session_absolute_timeout` | 默认闲置 8 小时、绝对 7 天；覆盖部署默认值 | 第 9.2 节 |
| 密码策略 `security.password_policy` | | 第 9.2.1 节 |
| 附件 MIME 白名单 `files.mime_allowlist` | 覆盖部署默认值 | 第 13.1.3 节 |
| CIMD 域名白名单 `oauth.cimd_allowed_domains` | 默认空 = 允许全部 | 第 9.3.3 节 |
| MCP 客户端策略 `mcp.client_policy` | 见 5.4 | 第 10.9.3 节 |
| 额度与频率 `quota.export_rows_per_day`、`quota.bulk_max`、`ratelimit.read_rps`、`ratelimit.write_rps` | 见下表 | 第 8.12 节 |
| 审计保留天数 `audit.retention_days` | 默认 365；0 = 永久，其余不少于 180 | 第 10.8、15.10 节 |
| 调用日志保留天数 `call_log.retention_days` | 默认 180；0 = 永久，其余不少于 180 | 第 10.8、15.10 节 |
| 助理行为记录保留天数 `agent.activity_retention_days` | 默认 180；0 = 永久，其余不少于 180 | 第 21.17.2 节 |
| 运行记录保留天数 `retention.records_days` | 默认 180；0 = 永久，其余不少于 30。到期删除通知、已结束的待办、连接器调用、沙箱命令执行结果、运行环境事件、定时任务运行记录、规则命中记录；助理对话不会自动删除 | 第 15.10.1 节 |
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

以下设置属于**部署级**，界面不提供：队列并发、`history.mask_sensitive`、内置定时任务时区（compose 的 `TZ`）、KEK（`./data/secrets/kek`）。单 compose 交付不挂载配置文件，也不提供功能开关；功能默认开启，沙箱不可用时由启动自检自动降级并在日志说明。

## 7. 应用管理

"平台管理 → 应用"（`platform.app.*`）。

| 操作 | 能力 | 说明 |
|---|---|---|
| 新建 | `platform.app.create` | 空白应用，或选择内置模板（12 个），见 [模板使用](app/templates.md) |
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
- **审计只记录成功的调用**。被拒绝、校验失败、需要确认、执行出错的调用只记入调用日志（默认保留 180 天，`call_log.retention_days`）（第 10.8 节）。
- 审计中同时记录用户与客户端（`user_id`、`client_id`），以及调用通道（界面、MCP、流程、AI 助手），可以区分用户本人与 Agent 的操作。
- 参数中的敏感字段值、密码、密钥、文件内容记为 `***`。
- 读取敏感字段（DSL 中 `x-zeokeel-sensitive: true`）会产生字段级审计；附件下载也会记审计（第 13.1.4 节）。
- 默认保留 365 天，按月清理（`audit.retention_days`）。
- **网络日志的保留下限**：审计、调用日志、沙箱出网记录、助理行为记录属于网络日志。《网络安全法》第二十一条要求网络日志留存不少于六个月，因此这几项保留天数只能设为 0（永久保留）或不少于 180 天；设置页会拒绝更小的值。配置文件里的出网记录保留天数 `runtime.egress.retention_days` 小于 180 时按 180 天执行。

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
- Prometheus 指标（第 15.7 节）与仓库中的告警规则 `deploy/prometheus/zeokeel-alerts.yaml`（第 15.8 节；该文件不随 Release 附件发布，按需自行加载到监控系统）。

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

### 评估同时执行数

上线一两周后，用下面的只读查询看最近 14 天助理任务的实际负载，再决定要不要调整机器或 "运行环境 → 资源限额" 里的同时执行数（推荐配置的估算方法见 [安装与部署](install.md#推荐配置)）。把查询保存为 `concurrency.sql`，在 compose 目录执行：

```bash
docker compose exec -T -e PGOPTIONS="-c default_transaction_read_only=on" db \
  psql -U postgres -d zeokeel -x < concurrency.sql
```

```sql
-- 只读：最近 14 天助理任务的同时执行情况（按分钟采样）。
WITH sc AS (
  SELECT task_id, at, payload->>'to' AS to_state,
         lead(at) OVER (PARTITION BY task_id ORDER BY seq) AS next_at
  FROM platform.agent_task_event
  WHERE type = 'state_change' AND at > now() - interval '15 days'
), running AS (
  SELECT t.user_id, sc.at AS s, coalesce(sc.next_at, now()) AS e
  FROM sc JOIN platform.agent_task t ON t.id = sc.task_id
  WHERE sc.to_state = 'running'
), minutes AS (
  SELECT generate_series(date_trunc('minute', now() - interval '14 days'), now(), interval '1 minute') AS m
), per_min AS (
  SELECT m.m, count(r.*) AS tasks, count(DISTINCT r.user_id) AS users,
         (SELECT count(*) FROM platform.sandbox_exec_result x
           WHERE x.started_at < m.m + interval '1 minute' AND coalesce(x.ended_at, now()) > m.m) AS cmds
  FROM minutes m LEFT JOIN running r ON r.s < m.m + interval '1 minute' AND r.e > m.m
  GROUP BY m.m
), daily AS (
  SELECT date_trunc('day', s) AS d, count(DISTINCT user_id) AS active_users FROM running GROUP BY 1
)
SELECT
  (SELECT count(*) FROM platform.users WHERE NOT is_service AND left_at IS NULL)        AS 在职员工,
  (SELECT round(avg(active_users), 1) FROM daily)                                     AS 日均使用助理人数,
  (SELECT max(tasks) FROM per_min)                                                    AS 峰值同时执行任务,
  (SELECT percentile_cont(0.95) WITHIN GROUP (ORDER BY tasks) FROM per_min
     WHERE extract(isodow FROM m) < 6 AND extract(hour FROM m AT TIME ZONE 'Asia/Shanghai') BETWEEN 9 AND 17) AS 工作时段P95同时执行,
  (SELECT max(users) FROM per_min)                                                    AS 峰值同时在用人数,
  (SELECT max(cmds) FROM per_min)                                                     AS 峰值同时运行命令,
  (SELECT round(100 * (SELECT coalesce(sum(extract(epoch FROM coalesce(ended_at, now()) - started_at)), 0)
                         FROM platform.sandbox_exec_result WHERE started_at > now() - interval '14 days')
                / nullif((SELECT sum(extract(epoch FROM e - s)) FROM running WHERE s > now() - interval '14 days'), 0), 1)) AS 命令时间占执行时间百分比;
```

| 结果 | 怎么看 |
|---|---|
| 峰值同时执行任务、工作时段 P95 同时执行 | 接近或超过当前同时执行数时，任务在排队；P95 长期高于同时执行数，就该调大同时执行数或换更大的机器 |
| 峰值同时在用人数 ÷ 在职员工 | 高峰时同时让助理办事的员工比例，对照推荐配置里的 12%（一般）与 1/3（重度） |
| 峰值同时运行命令 | 同一时刻真正在跑沙箱命令的任务数，内存按它估算 |
| 命令时间占执行时间百分比 | 任务时间里有多少在跑命令；比例越低，同样的内存能容纳越多同时执行的任务 |

查询按分钟采样 14 天，员工多、任务多时要跑几十秒，建议在下班后执行。

## 11. 通知

- 站内通知：用户在 "通知" 中查看并标记已读（`platform.notification.list` / `mark_read`）。
- 邮件通知：审批、@提及、自动化产生的通知可同时发邮件；单 compose 当前未暴露 SMTP 配置，未配置时只发站内通知（第 15.1.2 节）。
- 平台管理员可以发送通知（`platform.notification.send`，可发给用户或某应用角色的成员）。

## 12. AI 助理：启用与概览

"平台管理 → AI 助理"（`/admin/assistant`）汇总员工开始使用个人助理前需要准备的事项（就绪清单）：AI 模型、用量与计费、运行环境（助理电脑）、浏览器插件、Skill。每项显示 "已就绪 / 可选 / 需要处理"，点进去即到对应页面；技术原因只在 "技术详情" 中显示。

- **最少只需要配置 AI 模型**（`/admin/ai`）：员工即可在工作台与助理对话、让助理查询和操作自己有权限的应用。助理电脑在支持的 Linux 宿主上默认启用（无需配置开关），浏览器插件可在 `/admin/browser` 按需开启；未配置模型时助理不可用，其余功能正常。
- **用量与计费**（`/admin/billing`）：默认只记录用量、不拦截。需要控制花费时设置组织 / 部门 / 个人预算和模型价目，再开启拦截。员工在 "我的 → 用量"（`/me/usage`）查看自己的用量。
- **助理免确认**（默认开启）：在 "AI 助理" 页的 "助理自动执行规则" 卡片里。开启时，员工自己的助理任务（对话、IM、定时任务）不再询问网站授权、命令执行、修改业务数据、连接器发送和网页里的提交，直接执行并照常写审计。仍然要确认的：外部系统委托的任务（MCP 客户端、Webhook）、应用要求人工确认的操作（删除、高风险）、审批流程。**安全提示：** 开启后，网页或外部资料里的诱导内容可能借员工身份执行命令、改数据、发消息，只能事后从审计和浏览器活动时间线追查；对此敏感的部署请关闭。关闭后恢复逐项确认，员工可以在确认卡上设 "总是允许"（同一卡片里的 "允许员工设置总是允许" 和 "可自动执行的最高风险" 控制这部分）。
- **助理人设与组织守则**：在 "AI 助理" 页的同名卡片里设置助理的默认名字、默认守则模板（员工没写过守则时使用）和组织守则（员工不能覆盖，例如 "不得对外发送客户数据"）。卡片只显示记忆的数量统计，管理员看不到员工的守则与记忆内容。
- **员工定时任务**（`/admin/routines`）：查看全员定时任务的概况与列表（可按员工、状态筛选），可以填写原因暂停或恢复某个定时任务，员工会收到通知且不能自己恢复。每人定时任务数（默认 20）和最短间隔（默认 15 分钟）是平台设置 `agent.routines_per_user`、`agent.routine_min_interval_minutes`。
- **助理知道的当前时间**：助理每次开始处理员工消息时，自动带上当天日期、星期、时间、时区（平台时区），以及员工的姓名、主部门、公司名称、身份与应用角色、界面语言；公司名称取员工主部门往上的根部门。组织架构里部门名称不对时，助理说出的公司名也会不对。
- **暂停某个员工的助理**：在 "AI 助理" 页的暂停名单中添加（分级管理员只能暂停或恢复自己可以管理的员工，不能操作自己、平台管理员或同级、上级的分级管理员）；被暂停的员工发消息时会看到 "管理员已暂停你的 AI 助理"。
- **数据可见性**：员工与助理的对话、工作区文件只有员工本人能看，平台不提供管理员查看对话的界面；助理调用应用能力照常记入审计（调用通道为 "助理"），助理电脑出网按主机记录，浏览器动作记入审计。为排查问题，平台管理员可查看任务的执行记录。

### 12.1 联网搜索与网页读取

**接入方式**：在 "模型与计费"（`/admin/models`）添加渠道时选择接口类型：

| 接口类型 | 适用 | 服务地址示例 |
|---|---|---|
| OpenAI 兼容接口 | 通义千问、DeepSeek、vLLM 自建模型与各类模型网关（Chat Completions 接口） | `https://dashscope.aliyuncs.com/compatible-mode/v1` |
| OpenAI Responses | OpenAI 官方与支持 `/v1/responses` 的网关；能返回推理摘要 | `https://api.openai.com/v1` |
| Anthropic | Claude 系列模型（Messages API） | `https://api.anthropic.com` |

**模型参数**：模型对话框里的 "模型参数" 表格可以加厂商特有的请求参数，每次请求原样带上，例如 `temperature` = `0.7`、Qwen 的 `enable_thinking` = `false`、OpenAI 的 `reasoning` = `{"effort":"low"}`。值是合法 JSON 时按 JSON（数字、`true` / `false`、`{…}`），其他按文字；要传 `"0.7"` 这样的文字请加引号。模型名、消息、工具、流式和输出上限由平台填写，不能在这里设置；最多 20 个参数。填好后点 "测试" 会带上表格里的参数（不用先保存），模型不认识某个参数时测试结果会显示模型服务的报错。

**上下文长度**：在 "AI 模型" 页的每个模型表单里填写（默认模型在页面上方，其他模型在 "更多模型" 的编辑对话框）。按模型说明填写一次能处理的长度（常见 32000、64000、128000 token），不填按 128000。对话接近这个长度时，助理会自动省略较早的结果并整理摘要；如果员工看到 "对话内容超过了模型能处理的长度"，说明这里填得比模型实际支持的大，调小即可。

"平台管理 → AI 模型"（`/admin/ai`）页面底部的 **联网搜索与网页读取** 卡片：

- **联网搜索**（默认关闭）：选择搜索服务并填写地址与 API Key，点 **测试搜索** 确认能搜到结果后保存。支持：
  - **SearXNG**（自建开源元搜索，企业内网首选）：地址如 `http://searxng.intra:8080`，不需要 API Key；需要在 SearXNG 的 `settings.yml` 的 `search.formats` 中加入 `json`。
  - **Bing 搜索**、**Brave 搜索**、**Tavily**、**博查 AI 搜索**：填写对应服务的 API Key；地址留空使用官方地址，也可以填企业的代理或网关地址。
  - **自定义接口**：企业已有搜索接口时，填写 URL 模板（`{query}`、`{count}`、`{language}`、`{region}` 占位符）、请求头（可用 `{apiKey}`）、POST 请求体模板，以及结果数组路径和标题 / 链接 / 摘要 / 发布时间字段（点分路径，如 `data.items`）。
  - API Key 加密保存，页面只显示 "已设置"，不会再显示原文；可以替换或清除。
  - 默认返回条数（1–10）、语言 / 地区、超时可调。没有开启或配置不完整时，员工的助理不会搜索，也不会提到搜索。
- **网页读取**（默认开启）：助理可以读取员工给出或搜索到的网址。**不限制地址**——助理可以读取平台服务器能访问到的任何网址，包括内网系统和没有登录保护的内部接口（这是按 "内网不设防" 做出的产品决定）。不接受时在这里一键关闭。可调读取超时（默认 20 秒）与网页大小上限（默认 5 MB）。
- **代理**：联网请求由平台服务器发出；单 compose 当前未暴露 `HTTP_PROXY` / `HTTPS_PROXY` 配置，默认直连，如需经企业代理请在部署网络层配置；内网地址直连。
- **用量与审计**：每次搜索在 "用量与计费" 中记为用途 "联网搜索（次）"（费用为 0，搜索服务的费用由贵司与服务商结算），可按用途筛选；每次搜索与网页读取都写入审计（记录搜索词或网址、结果条数或状态码，不记录网页正文）。
- **安全**：搜索结果和网页内容按外部资料处理。关闭 "助理免确认" 时，助理读过之后的写操作会请员工确认；免确认开启时（默认）不再确认，见第 12 节的安全提示。

**试点建议：** 首期试点可先使用 "助理 + 应用"。助理电脑在单 compose 环境按 [助理电脑上线验收](sandbox-acceptance.md) 完成真实沙箱命令、隔离检查与重启/升级演练后再对试点员工开放；浏览器插件在完成真实 Chrome / Edge 端到端与非作者安全评审后开放（目前只在 Linux 版 Edge 159 上实测过睡眠标签页唤醒，经插件完整动作链路的端到端还没有验收，见第 14 节）。单 compose 交付不提供关闭助理电脑的功能开关；沙箱不可用的宿主会自动降级并在日志说明。

## 13. 助理电脑（用户隔离运行时）

助理电脑让助理为员工执行命令、运行脚本、处理文件：每个对话一个隔离的运行环境（默认 8 小时，空闲到期自动回收），员工的个人工作区跨会话保留。**在支持的 Linux 宿主上默认启用**；不需要单独镜像、额外编排文件或功能开关。宿主缺少 cgroup v2/user namespace、rootfs 挂载失败等情况下，启动日志会打印明确原因，助理电脑自动降级，其他功能继续可用。

### 13.1 前置条件

| 项目 | 要求 |
|---|---|
| 操作系统 | Linux amd64；内核支持 user namespace、cgroup v2。Windows 容器、macOS Docker Desktop 不支持（沙箱自动降级为 "只对话 + 调用应用"，不影响其他功能） |
| 镜像 | 单本体镜像 `ghcr.io/zeokeel/zeokeel:v1.0.1`（以 root 运行，内含 iproute2、nftables、e2fsprogs、`/app/sandbox.img` 与 `/etc/subuid`、`/etc/subgid`） |
| 容器权限 | compose 已设置：`user: "0:0"`、`cap_add: [SYS_ADMIN, MKNOD, SETUID, SETGID, CHOWN, DAC_OVERRIDE, FOWNER, FSETID, KILL, NET_ADMIN, SYS_RESOURCE]`、`seccomp=unconfined`、`apparmor=unconfined`、`cgroup: private`、只读根与 device cgroup 规则（`b 7:*`、`c 10:237`）。compose 不映射 `/dev/loop-control` 节点；启动代码在节点不存在时自行 `mknod`。**不使用 `--privileged`**；不要删除这些设置 |
| cgroup | 不挂载宿主机 cgroup。启动代码在容器自己的 cgroup 内创建 `/sys/fs/cgroup/zeokeel` 并启用 `cpu`/`memory`/`pids`；沙箱占用的资源计入 `zeokeel` 容器，受容器资源限制约束；没有独立初始化服务 |
| uid 区间 | 每位员工固定一个 uid，默认区间 `runtime.uid_range: 100000-2147483647`（约 21 亿个，不限员工人数）；镜像内置 `/etc/subuid`、`/etc/subgid`（`root:100000:2147383648`）覆盖它。从老版本升级时，配置里的老默认值 `100000-165535` 自动按新默认处理，已分配的 uid 不变 |
| 工作区卷 | `./data/users` 挂到 `/var/lib/zeokeel/users`，持久化并纳入备份；不能放在 NFS/tmpfs，不要在多实例间共享（当前单 compose 为单实例） |
| 同时执行数 | 在 `/admin/runtime` 的「资源限额」标签顶部。它决定每台服务器**同一时刻有多少个员工的助理任务在执行**（对话、定时任务等，会用到助理电脑），**不限制员工人数**：所有员工都能用助理，超出的任务排队，前面的完成后依次执行，员工的对话优先。默认「自动」：按本机内存的 80% 计算，每个任务约 1 GB，例如 128 GB 内存 → 102 个。从老版本升级上来也是自动，除非你手动设置。可以改成手动设置一个数（1–100000），保存后几秒内生效，不用重启；调小时正在执行的任务不受影响。如果把每条命令的内存上限调高了很多，建议相应调小这个数，避免同时执行的任务加起来超过本机内存 |
| 资源限额 | 在 `/admin/runtime` 的「资源限额」设置全局默认：CPU（默认 1 核）、内存（默认 1024 MB）、工作区空间（默认 2048 MB）、会话临时空间（默认 2048 MB）。在「用户」页（`/admin/users`）员工那一行的操作菜单里点「资源限额」，可以给这名员工单独设置 CPU、内存、工作区空间，每项都能改回「沿用默认」。只有平台管理员能改，分级管理员不能改。CPU 和内存从员工下一条命令起生效；工作区空间调大立即生效，调小时如果已用空间超过新上限则暂不缩小并提示员工清理。会话临时空间存放 `apt-get` 安装的软件和临时文件，重置环境或会话结束后清空，不计入工作区空间 |
| 基础镜像（rootfs） | 镜像内置 `/app/sandbox.img`（SquashFS + zstd 单层只读镜像；含 Node 26.15、Python 3、OfficeCLI、LibreOffice（导出 PDF）、中文 OCR 与办公软件、`zeokeel-call`）；启动代码只读 loop 挂载到容器内 `/run/zeokeel/sandbox/<sha256>`，作为沙箱 overlay lowerdir。**不落宿主机、不解压碎文件、不需要手工导入或列出 rootfs**；升级随本体镜像更新 |
| 磁盘 | 按每人 2 GB 工作区估算（500 人约 1 TB，含冗余约 2 TB）；每人上限默认 2 GB。`runtime.disk.mode: auto`（启动入口固定渲染）：宿主能使用 loop 且镜像带 e2fsprogs 时为**硬限制**（每人稀疏 ext4 镜像 `users/.disks/<用户>.img`，`df` 显示配额）；否则退回软限制（平台定期测量，满时拒绝新命令）。`./data` 必须在本地 ext4/xfs；宿主缺 loop 模块/容器无 loop 设备权限时启动代码告警、沙箱自动降级（平台仍可启动；修复宿主后重启容器；推荐 `sudo modprobe loop`） |

### 13.2 使用与检查

单 compose 交付没有"启用助理电脑"步骤：`docker compose up -d` 后由启动代码自动完成 cgroup 委派、rootfs 挂载、首次初始化和 `runtime doctor` 自检，然后启动服务。容器默认渲染的配置为：

```yaml
assistant:
  enabled: true
runtime:
  enabled: true
  rootfs_dir: /run/zeokeel/sandbox
  users_dir: /var/lib/zeokeel/users
  cgroup_root: /sys/fs/cgroup/zeokeel
  egress:
    network: auto
```

检查步骤：

1. **查看启动日志**：`docker compose logs zeokeel`，确认出现"cgroup 委派初始化完成"、"sandbox.img 已只读挂载"；若自检未通过，日志会打印"警告：助理电脑（沙箱）当前环境自检未通过"与 doctor 详情，服务仍继续启动。
2. **运行自检**：
   ```bash
   docker compose exec zeokeel zeokeel runtime doctor
   docker compose exec zeokeel zeokeel runtime selftest
   ```
   `runtime doctor` 只做能力探测，要求无 `[ERROR]`（`disk` WARN 表示退回软限制，需记录原因）；`runtime selftest` 会在真实沙箱执行 `python3 --version && node --version`，必须输出 `Python 3.x` 与 `v26.x` 两行（不依赖模型/数据库）。
3. **管理员界面**：打开 `/admin/runtime` 确认状态为 "可以使用"；首次使用前在 `/admin/ai` 配置模型。
4. **真实命令验证**：用测试账号让助理执行 `python3 --version && node --version && pwd && df -h /mnt/workspace`，确认返回 Python 3、Node v26.15、`/mnt/workspace` 与配额；详见 [助理电脑上线验收](sandbox-acceptance.md)。
5. **上线验收**：由非作者验收人按 [助理电脑上线验收](sandbox-acceptance.md) 在目标 compose 环境完成 `runtime selftest`、真实对话命令、隔离检查与重启/升级/备份演练并登记。`runtime selftest` 是真实执行链自检；`runtime doctor` 只做能力探测。

单 compose 是一个实例，不提供多实例或多宿主共享工作区的配置；不要叠加其他编排文件或旧部署方式。

### 13.3 `zeokeel runtime doctor` 检查项

| 检查 | 含义 | 失败时的处置 |
|---|---|---|
| `runtime` | 运行时是否启用（镜像默认开启，无功能开关） | 查看启动日志；不支持时由自检自动降级，不能通过环境变量"打开" |
| `config` | 渲染出的运行时配置合法 | 检查 compose 是否被改动（如删除必需环境变量/挂载） |
| `userns`、`staging-mounts` 等环境探测 | 内核 user namespace、暂存挂载可用 | 使用支持 Linux amd64 的宿主与 compose 权限 |
| `cgroup` | cgroup v2 可委派，资源限额可强制 | 确认宿主为 cgroup v2，且容器未被改成非 root/移除 `/sys/fs/cgroup` 挂载；查看启动代码日志（由启动代码完成） |
| `image` | 容器以 root 运行（compose `user: "0:0"`） | 不要把 `zeokeel` 改成非 root；不要使用其它镜像变体 |
| `apparmor` | AppArmor 是否拦截挂载 | 确认 compose 的 `apparmor=unconfined` 未被移除 |
| `users-traverse` | 工作区目录各级父目录可被沙箱用户进入 | 把 `./data/users` 目录权限改为 0755 或 0711，确认目录不是 NFS/tmpfs |
| `base-image`、`base-image-tools` | sandbox.img 已只读 loop 挂载，且包含 bash、python3、node、`zeokeel-call` | 查看启动日志中 rootfs 挂载告警；确认宿主 loop 模块可用、compose 的 `MKNOD` 与 `device_cgroup_rules` 未被删除；启动代码会在节点缺失时自建 `/dev/loop-control`。不需要手工导入 rootfs |
| `subuid` | `/etc/subuid`、`/etc/subgid` 覆盖 uid 区间（不覆盖时只告警，平台直接写 uid 映射，不影响沙箱运行） | 使用发布镜像（内置 `root:100000:2147383648`）；不要改镜像 |
| `capabilities` | 容器 capability 齐全 | 恢复 compose 的 `cap_add` |
| `egress`、`egress-proxy` | 出网代理配置与本机端口可用 | 检查 compose/网络是否被修改；查看日志中的端口占用 |
| `egress-network` | 强制出网所需的 `NET_ADMIN` 与 `ip` / `nft` | 恢复 compose 的 `NET_ADMIN` 与镜像（已含 ip/nft）；不要移除 |
| `disk` | 磁盘配额是硬限制（每人磁盘镜像）还是软限制 | 硬限制要求宿主 loop 模块可用、容器可访问 loop 设备（compose `MKNOD` + `b 7:*`/`c 10:237` 规则）；软限制时记录原因，数据不会丢失 |

### 13.4 日常运维

- 到期回收、空间回收、出网记录清理由 `zeokeel serve` 每 5 分钟自动执行，无需外部定时任务。
- `/admin/runtime`：使用概况、每个运行环境的磁盘用量；可停止或重置某个运行环境（员工工作区不受影响）。
- 出网：助理电脑访问外部地址完全开放但一律经平台代理并按主机记录（保留 180 天）；访问本机、云元数据、平台数据库与其他员工的运行环境一律拒绝。
- 资源：员工在助理电脑里看到的 CPU 核数、内存与磁盘大小就是分配给他的配额（`nproc`、`free`、`df`），编译、`npm install` 等会按配额决定并发，不会因为看到整台服务器而被内存上限杀掉。
- 磁盘镜像：从软限制切换到硬限制后，员工已有的工作区会在下次使用时自动迁入镜像；迁移失败（例如原数据已超过上限）时保持原样继续按软限制使用，执行结果中会提示原因，数据不会丢失。调大上限立即生效；调小只在员工没有命令执行且用量允许时生效。
- 备份：工作区与磁盘镜像（`./data/users/.disks/`）属于员工数据。按 [备份与恢复演练](restore.md) 在 `docker compose down` 后复制整个 `./data`；不要在线复制正在使用的 `pgdata` 或 `.disks` 镜像。rootfs 由镜像提供，不需要备份。
- 回退：单 compose 没有功能开关；沙箱不可用时由启动自检自动降级并打印原因。需要回退版本时，先备份 `./data`，再使用对应版本的 compose 与镜像；员工工作区保留。若只需暂停某员工的助理，使用 `/admin/assistant` 的暂停名单。

## 14. 浏览器插件

员工安装平台提供的浏览器插件并与自己的账号配对后，助理可以在员工的浏览器里打开网页、读取页面、执行操作（使用员工自己的登录状态）。

- **总开关：** "平台管理 → 浏览器插件"（`/admin/browser`），默认开启；关闭后立即断开全部插件连接，员工无法再配对，助理也不再使用浏览器。同页显示全员已连接的设备、在线状态与最近在线时间；浏览器动作记入审计。
- **员工安装（Chrome / Edge）：** 员工在 "我的 → 浏览器"（`/me/browser`）下载插件包（平台地址 `/browser/extension.zip`），解压后在浏览器扩展页打开 "开发者模式" → "加载已解压的扩展程序" 选择解压目录。页面上有图文步骤。
- **配对：** 在 `/me/browser` 点 "连接这台浏览器"，页面生成 10 分钟有效的连接码；插件图标出现提示，员工点开插件确认 "将这台浏览器连接到 <平台>" 即完成（也可以在插件里手动输入平台地址与连接码）。配对长期有效，可在 `/me/browser` 随时断开。
- **安全：** 平台必须使用 HTTPS（`wss://`）。"助理免确认" 开启时（默认，第 12 节），员工自己的助理任务不再询问网站授权，网页里的提交也直接放行，动作照常记入审计；关闭后，助理在网页上提交、付款等非幂等操作前会请员工逐次确认，员工按网站授权。
- **多实例：** 不需要会话粘滞。连接码、在线设备、待确认请求都保存在数据库，任一实例生成的连接码可在任一实例兑换；插件连在哪个实例，助理在别的实例上发起的网页操作会转给该实例执行（约 0.5 秒内领取）。负载均衡只需允许 `/browser/bridge` 的 WebSocket 升级。实例异常退出后，其承接的连接最多 90 秒后显示为离线，插件会自动重连到其他实例。"浏览器活动" 时间线仍按实例记录（只显示当前实例上的近期活动）；完整记录以审计为准。
- **助理首次操作某个网站**（仅在关闭 "助理免确认" 时）：助理在对话里弹 "助理想在 <网站> 上操作你的浏览器，需要你允许" 卡片并发通知，最多等员工 8 小时；允许后同一任务内不再询问。提交、修改类网络请求仍需员工在浏览器里逐条确认（20 秒内）。
- **助理能做的操作：** 读取页面文字或可点击的元素、截图（支持看图的模型能直接看到截图，截图保存在员工工作区的任务归档区）、等待页面出现某段文字、点击、输入、选择下拉选项、按键、滚动、后退，以及关闭助理自己打开的标签页；以上都做不到时才执行脚本。读取、截图、滚动不需要员工允许；点击、输入、选择、按键与脚本一样，首次在某个网站使用前要员工允许，点击引发的提交请求仍逐条确认。员工自己打开的标签页助理不能关闭。
- **"正在调试此浏览器" 提示条：** 插件通过浏览器的调试接口（`chrome.debugger`）读取和操作页面，Chrome / Edge 会在窗口顶部显示 "「ZeoKeel 浏览器助手」已开始调试此浏览器"。这是浏览器强制显示的提示，表示助理正在操作；只读操作结束约 1 分钟后提示条自动消失，点击或输入过的页面在刷新或跳转前保持（用来拦截需要确认的请求）。员工点提示条上的 "取消" 会立即停止助理当前的网页操作，助理会在对话里说明并征得同意后再试。某个标签页打开了开发者工具（F12）时助理无法操作该页面。
- **助理标签组与停止：** 助理用 "打开网页" 打开的标签页放在一个单独的标签组里，组名为 "<助理名> 正在工作"（蓝色）；员工自己的标签页不会被移进来。助理正在操作的页面顶部有一条横幅 "<助理名>正在操作此页面 · 停止"，工具栏图标显示 "工作"，插件弹窗有 "停止助理" 按钮。员工点横幅上的 "停止"、弹窗的 "停止助理"、关闭整个助理标签组，都会立即中止当前操作，并让该任务之后不再操作浏览器（助理会在对话里说明做到了哪一步；员工重新发消息即可继续）。把某个标签页拖出助理标签组表示员工接管它：该页上进行中的操作停止，助理也不能再关闭它。
- **插件版本：** 结构化网页操作需要插件 0.3.0 及以上，标签组、横幅与 "停止" 需要 0.4.0 及以上，睡眠标签页的探测与唤醒需要 0.4.2；低于 0.3.0 的旧版插件仍可用，但助理只能执行脚本，并会提示员工到 `/me/browser` 重新下载安装。企业统一部署的插件随平台升级自动更新。
- **后台标签页睡眠（插件 0.4.2）：** 插件每次动作和执行脚本前，先检查页面能否在 3 秒内响应，不响应就唤醒，不切换员工当前的标签页，页面里填写的内容保留。唤醒后仍不响应时：助理打开的标签页会重新加载，重新加载后再检查网站，跳到别的网站（如会话过期转到单点登录页）就不读取；员工自己的标签页不重新加载，立即报 "页面没有响应"，请员工切到该标签页后重试。助理打开的标签页在助理工作期间不会被浏览器自动丢弃。
- **验证状态：** 睡眠标签页唤醒已在真实 Edge 159（Linux，睡眠时间设为 30 秒）上验证有效：页面恢复运行、填写的内容保留、前台标签页不变。**尚未验证**：Windows 与 macOS 上的 Edge（Windows 的睡眠还受 "效率模式" 影响），以及配对平台后由助理发起读取的完整端到端。在 Windows 上试点前，建议在 Edge 设置 → 系统和性能里把 "让不活动的标签页进入睡眠" 设为 30 秒，切走标签页等它变灰后让助理读取一次。

### 14.1 企业统一部署（组策略）

适合给大量员工电脑统一安装：员工不用下载安装包，插件自动安装、自动更新，平台地址已预置，员工只需在插件里点一次 "打开平台连接页面" 并确认连接（连接仍需员工本人确认，ADR-191）。

1. **生成签名私钥（只做一次）：** 在部署机上执行 `go run ./tools/extcrx -genkey /path/to/browser-ext.pem`（2048 位 RSA，文件权限 0600）。私钥决定扩展 ID：请妥善保管并备份，不要放进代码仓库；换私钥会改变扩展 ID，已下发的策略要重新下发。
2. **配置平台：** 设置配置项 `browser.extension_key_file: /path/to/browser-ext.pem`（或对应的环境变量 `<前缀>BROWSER__EXTENSION_KEY_FILE`；容器部署时把私钥以只读 secret 挂入），并确保 `server.public_url` 已配置，然后重启平台。平台据此提供：
   - `<public_url>/browser/ext/update.xml`：Chrome / Edge 检查更新用的更新清单；
   - `<public_url>/browser/ext/<品牌>-browser-<版本>.crx`：签名安装包（平台升级后插件随之自动更新）。
3. **在管理端取得策略片段：** "平台管理 → 浏览器插件"（`/admin/browser`）的 "企业统一部署（组策略）" 卡片显示扩展 ID、更新地址与签名包下载，并提供 Chrome 注册表（`.reg`）、Edge 注册表、Linux 策略文件、`ExtensionSettings` JSON 与托管配置 JSON 的下载。未配置私钥时卡片说明原因。
4. **下发策略：**
   - Windows：在组策略管理 / Intune 中设置 `ExtensionInstallForcelist` 为 `<扩展 ID>;<public_url>/browser/ext/update.xml`（或用 `ExtensionSettings` 设置 `installation_mode: force_installed`、`toolbar_pin: force_pinned`），并在 `3rdparty\extensions\<扩展 ID>\policy` 下设置 `platformUrl`（字符串，平台地址）。单台电脑可直接双击下载的 `.reg` 导入。Chrome 与 Edge 的注册表路径不同（`Policies\Google\Chrome` / `Policies\Microsoft\Edge`），分别下载。
   - Linux：把策略文件放到 `/etc/opt/chrome/policies/managed/`（Edge 为 `/etc/opt/edge/policies/managed/`）。
   - macOS：用 MDM 下发配置描述文件，内容同 `ExtensionInstallForcelist` 与托管配置 JSON。
5. **员工侧：** 重启浏览器后插件自动安装并固定到工具栏；插件弹窗显示 "企业已为这台浏览器预置平台 <主机>"，并且只接受该平台发出的连接码。

注意：Windows 与 macOS 上非 Chrome 网上应用店的扩展只能通过策略安装到加入域或由 MDM 管理的电脑；注册表片段占用强制安装列表的序号 "1"，已有其他强制安装的扩展时请改成未用的序号。也可以不经平台、在构建机上打包：`cmake --build build --target extension-crx`，私钥用 `-DZEOKEEL_EXTENSION_KEY=<文件>` 或上面的环境变量给出，没有私钥时跳过并说明。
