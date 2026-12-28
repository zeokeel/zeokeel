# 09 身份与认证

## 9.1 身份来源

| 来源 | 优先级 | 用户创建方式 |
|---|---|---|
| 本地账号 | P0 | 管理员创建，或首次安装时创建首个管理员 |
| OIDC（Azure AD、Okta、Keycloak、Authing 等提供标准 OIDC 的 IdP） | P0 | 首次登录时自动创建（可配置为 "仅允许已存在的用户"）；可按规则关联已有本地账号（见下） |
| 企业微信、钉钉、飞书（厂商登录适配器，第 9.1.2 节，ADR-083） | P1 | 同 OIDC；另支持通讯录同步（第 9.4 节） |
| LDAP / AD | P1 | 同上；另支持定时同步 |
| 服务账号 | P0 | 管理员创建 OAuth 客户端（`kind = service`）时自动创建对应的服务用户 |

OIDC 首次登录关联已有本地账号的规则（在 IdP 配置中指定；企业微信、钉钉、飞书同样适用）：

- 按 `email` 关联：必须要求 ID Token（或 UserInfo）中 `email_verified = true`；`email_verified` 缺失或为 false 时不关联，按 "新建用户" 或 "拒绝登录" 处理（取决于是否允许自动创建）。比较时 email 小写。
- 按 `preferred_username` 关联：默认**关闭**，只能由 `platform_admin` 对单个 IdP 显式开启（只应对用户名由企业统一分配的 IdP 开启）。
- 已经关联过（`platform.user_identity` 中有 `(idp_id, sub)`）的身份始终按 `sub` 映射，不再按 email 或用户名重新关联。
- `system` 用户（第 8.3 节）和服务用户不能被关联；已停用的用户、以及在同一 IdP 中已关联了其他 `sub` 的账号也不关联。
- 以上关联规则 LDAP 同样适用（"preferred_username" 对应用户名属性）。**默认不按 email、也不按用户名关联**：两者都要在 IdP 配置中显式开启。
- 自动创建的用户：用户名取 IdP 提供的用户名（小写，须符合用户名规则、不是保留名、未被占用），其次取已验证邮箱的 `@` 前部分（同样的条件，ADR-550），否则为 `<kind>_<sha256(idp_id ‖ sub) 前 12 位>`；email 只在已验证且未被其他用户占用时写入；无本地密码。每次登录同步显示名（第 9.4 节）。

### 9.1.1 IdP 配置（`platform.idp.config`）

`platform.idp.config` 是非敏感配置（JSON）；敏感值存在 `platform.idp.secret`（OIDC 为客户端密钥，LDAP 为服务账号绑定密码），以 `dek_platform_secrets` 加密（第 4.4 节）。配置类型只在 `internal/platform` 定义一份（`OIDCConfig` / `LDAPConfig`，含 `Validate()`），`platform.idp.create` / `update` 用它严格解码（拒绝未知字段）、校验并补默认值，`auth` 直接使用同一类型解析，二者字段名不会分叉。字段名一律 camelCase（与其他 API 一致）。

**关联规则（OIDC 与 LDAP 共用）：**

| 字段 | 类型 | 默认 | 必填 | 含义 |
|---|---|---|---|---|
| `existingUsersOnly` | bool | `false` | 否 | 为 `true` 时不自动创建用户（"仅允许已存在的用户"），未能按 `sub` 映射或关联时拒绝登录 |
| `linkEmail` | bool | `false` | 否 | 首次登录按 email 关联已有账号（要求 email 已验证，小写比较） |
| `linkUsername` | bool | `false` | 否 | 首次登录按用户名关联已有账号；只应对用户名由企业统一分配的 IdP 开启 |

**OIDC（`kind = oidc`）：**

| 字段 | 类型 | 默认 | 必填 | 含义 |
|---|---|---|---|---|
| `issuer` | string | — | 是 | IdP 的 issuer，必须是 `https://` 地址；ID Token 的 `iss` 必须与之相同 |
| `clientId` | string | — | 是 | 在 IdP 登记的客户端 ID；ID Token 的 `aud` 必须包含它 |
| `scopes` | string[] | `["openid","profile","email"]` | 否 | 授权请求的 scope，必须包含 `openid` |
| `endpoints` | object | 无（使用发现文档） | 否 | 不提供 `/.well-known/openid-configuration` 的 IdP 手工配置端点，见下表；给出时不再请求发现文档 |
| `claims` | object | 见下表 | 否 | 声明名映射（IdP 使用非标准声明名时配置） |
| `useUserInfo` | bool | `false` | 否 | 另请求 UserInfo 端点并合并声明：ID Token 中已有的声明优先；UserInfo 的 `sub` 必须与 ID Token 相同，否则登录失败 |
| `tokenAuthMethod` | string | `client_secret_basic` | 否 | 令牌端点的客户端认证：`client_secret_basic` 或 `client_secret_post` |
| `caCert` | string | 空 | 否 | 额外信任的 CA 证书（PEM，可多张）：IdP 的证书由企业内部 CA 签发时填写；发现文档、JWKS、令牌与 UserInfo 请求在系统根证书之外信任它；必须能解析出至少一张证书（ADR-550） |
| `existingUsersOnly` / `linkEmail` / `linkUsername` | | | | 见关联规则 |

`endpoints`：

| 字段 | 类型 | 默认 | 必填 | 含义 |
|---|---|---|---|---|
| `authorizationEndpoint` | string | — | 是 | 授权端点（`https://`） |
| `tokenEndpoint` | string | — | 是 | 令牌端点（`https://`） |
| `jwksUri` | string | — | 是 | ID Token 签名公钥（`https://`） |
| `userinfoEndpoint` | string | 无 | 否 | UserInfo 端点（`https://`）；`useUserInfo` 需要它 |
| `idTokenSigningAlgValuesSupported` | string[] | RS256/384/512、ES256/384/512、PS256/384/512、EdDSA | 否 | 接受的 ID Token 签名算法（不接受 `none` 与 HMAC） |

`claims`：

| 字段 | 类型 | 默认 | 必填 | 含义 |
|---|---|---|---|---|
| `subject` | string | `sub` | 否 | 外部身份标识（`user_identity.subject`）的声明；钉钉配置为 `unionid`，与组织同步写入的标识一致（第 9.4.1 节）；声明缺失时登录失败 |
| `username` | string | `preferred_username` | 否 | 用户名声明（自动创建与按用户名关联） |
| `email` | string | `email` | 否 | email 声明 |
| `emailVerified` | string | `email_verified` | 否 | email 是否已验证的声明；值为布尔 `true` 或字符串 `"true"` 视为已验证 |
| `name` | string | `name` | 否 | 显示名声明 |

外部身份标识默认取 ID Token 的 `sub`，可用 `claims.subject` 映射（ID Token 签名、`iss`、`aud`、`nonce` 校验不变）。

**企业微信、钉钉、飞书**不按 OIDC 接入：企业微信、钉钉的网页登录不签发 ID Token，飞书的 ID Token 不携带企业内的用户标识，只能用各自的 "授权码换用户信息" 接口，见第 9.1.2 节的专用类型（ADR-083；原 "按通用 OIDC 接入、不内置厂商预设" 的设想作废）。

**LDAP / AD（`kind = ldap`）：**

| 字段 | 类型 | 默认 | 必填 | 含义 |
|---|---|---|---|---|
| `url` | string | — | 是 | `ldaps://host[:636]` 或 `ldap://host[:389]` |
| `startTls` | bool | `false` | 否 | `ldap://` 连接后执行 StartTLS |
| `caCert` | string | 空 | 否 | 额外信任的 CA 证书（PEM）：`ldaps://` 与 StartTLS 在系统根证书之外信任它（登录与组织同步都用，ADR-550） |
| `allowInsecure` | bool | `false` | 否 | 允许不加密的 `ldap://`。**默认拒绝明文**：`ldap://` 既未开启 `startTls` 也未开启本项时配置校验失败、登录返回 `unavailable`。只用于测试或可信内网 |
| `bindDn` | string | 空（匿名搜索） | 否 | 搜索用户时绑定的服务账号 DN；密码存在 `platform.idp.secret` |
| `baseDn` | string | — | 是 | 搜索基准 DN（子树搜索） |
| `userFilter` | string | `(&(objectClass=person)(uid={username}))`（保存时补入） | 否 | 搜索用户的过滤器，必须包含 `{username}`（替换为按 RFC 4515 转义后的登录名）；结果必须恰好一条，否则按用户名或密码错误处理 |
| `attributes.subject` | string | `entryUUID` | 否 | 外部身份标识（`user_identity.subject`）的属性；`dn` 表示用条目 DN；`objectGUID`、`objectSid`（AD 二进制属性）存为十六进制 |
| `attributes.username` | string | `uid` | 否 | 用户名属性（AD 通常为 `sAMAccountName`） |
| `attributes.email` | string | `mail` | 否 | email 属性 |
| `attributes.name` | string | `displayName` | 否 | 显示名属性 |
| `emailVerified` | bool | `false` | 否 | 为 `true` 时目录中的 email 视为已验证（可用于 `linkEmail`） |
| `syncUserFilter` | string | `(objectClass=person)` | 否 | 组织同步（第 9.4.1 节）搜索全部人员的过滤器，**不能**含 `{username}`；AD 建议 `(&(objectCategory=person)(objectClass=user))` |
| `departmentFrom` | string | `ou` | 否 | 组织同步的部门来源：`ou`（按人员 DN 的 OU 路径构造部门树）、`attribute`（取 `attributes.department` 属性，扁平）、`group`（取 `groupFilter` 下的组，组嵌套为上下级） |
| `groupFilter` | string | `(\|(objectClass=groupOfNames)(objectClass=groupOfUniqueNames)(objectClass=group))` | 否 | `departmentFrom = group` 时搜索组的过滤器 |
| `pageSize` | int | `500` | 否 | 同步搜索的分页大小（RFC 2696 Paged Results），1–1000 |
| `positionMap` | object | 无 | 否 | 职务文本 → 岗位编码（`platform.position.code`）；配置后同步按映射整体替换同步人员的岗位（第 9.4.2 节，ADR-079），未映射的职务只写入成员关系的职务 |
| `attributes.manager` / `title` / `department` / `leader` | string | `manager` / `title` / `department` / `managedBy` | 否 | 组织同步的属性映射：直属上级（DN）、职务、部门（`attribute` 模式）、OU / 组的负责人（DN） |
| `attributes.disabled` | string | 无 | 否 | 另行表示离职的属性（值为 `true` / `1` / `yes` 时视为停用）；AD 的 `userAccountControl` 0x2 位与 `nsAccountLock = true` 始终识别 |
| `existingUsersOnly` / `linkEmail` / `linkUsername` | | | | 见关联规则 |

LDAP 登录：登录页（桌面与移动端）在 `GET /auth/idps` 有 `kind = ldap` 的身份源时，于账号密码表单上方显示 "账号类型"（各目录与 "平台账号"，默认第一个目录；账号密码登录关闭时只列目录且表单仍显示），提交时带该目录的 `idp`（ADR-550）。`POST /auth/login`（带 `idp` 字段）→ 以服务账号绑定 → 按 `userFilter` 搜索唯一条目 → 以条目 DN 和用户输入的密码绑定。空密码一律拒绝（防止"未认证绑定"被当作成功）。连接、搜索、绑定超时 10 秒。连不上目录（地址、端口、证书）返回可重试的 `503 unavailable`，提示检查目录地址与证书（ADR-550）。失败计数、锁定、TOTP / WebAuthn 第二步与本地登录相同（第 9.2.1 节）；没有本地密码的 LDAP 用户重新认证时用目录密码（第 9.2.4 节）。

### 9.1.2 企业微信、钉钉、飞书（`kind = wecom | dingtalk | feishu`，ADR-083）

三家各自的 "授权码换用户信息" 接口不同，平台为每家内置一个登录适配器（`internal/auth/im.go`），出站调用由共享包 `internal/outbound/imapi` 完成（应用级访问令牌按 `(厂商, 地址, 应用 ID, Secret)` 的摘要进程内缓存到 `expires_in − 300 秒`，遇到令牌失效错误码时丢弃缓存并重试一次）。配置类型 `platform.IMConfig`（`internal/platform/idpconfig_im.go`），严格解码、校验并补默认值，规则同第 9.1.1 节。

| 字段 | 类型 | 默认 | 必填 | 含义 |
|---|---|---|---|---|
| `clientId` | string | — | 是 | 企业微信 `corpId`；钉钉应用 `AppKey`（Client ID）；飞书 `App ID` |
| `agentId` | string（数字） | — | 企业微信必填；钉钉开启 `messaging` 时必填 | 企业微信自建应用 / 钉钉企业内部应用的 AgentId（扫码登录与工作通知使用）；飞书不使用 |
| `corpId` | string | — | 否 | 仅钉钉：企业 corpId（仅记录）；企业微信即 `clientId` |
| `domain` | string | `feishu` | 否 | 仅飞书：`feishu`（`open.feishu.cn`）或 `lark`（`open.larksuite.com`） |
| `subjectField` | string | `user_id` | 否 | 仅飞书：外部身份取 `user_id`、`union_id` 或 `open_id`（与通讯录同步一致，保存后不应修改） |
| `qrLogin` | bool | `true` | 否 | 登录页显示 "扫码登录" 入口 |
| `inAppLogin` | bool | `true` | 否 | 在该 IM 客户端内打开时自动免登（第 12.6 节）。与 `qrLogin` 同时为 `false` 表示**不用于登录**（只用于通讯录同步 / 工作通知，ADR-422）：`GET /auth/idps` 不列出，登录与重新认证端点返回 403 |
| `messaging` | bool | `false` | 否 | 推送个人工作通知（第 11 章 `notify.im`，ADR-084） |
| `messageKinds` | string[] | `["approval","mention"]` | 否 | 推送哪些类别的通知（`approval`、`mention`、`automation`、`system`、`sla`、`agent_task`；个人还可在通知设置中关闭，ADR-093；`agent_task` 目前仅站内通知） |
| `emailVerified` | bool | `false` | 否 | 为 `true` 时厂商返回的 email 视为已验证（可用于 `linkEmail`）；只应在邮箱由企业统一分配时开启 |
| `existingUsersOnly` / `linkEmail` / `linkUsername` | | | | 见关联规则 |

`platform.idp.secret` 存 JSON `{"app": "<应用 Secret>", "contact": "<通讯录 Secret，可选>"}`（加密同第 9.1.1 节）；管理界面分别填写，`platform.idp.create` / `update` 收到普通字符串时按 `{"app": …}` 保存。登录与工作通知用 `app`；组织同步用 `contact`，未设置时用 `app`（企业微信通讯录接口通常需要 "通讯录同步" 的 Secret）。

| 项目 | 企业微信（`wecom`） | 钉钉（`dingtalk`） | 飞书（`feishu`） |
|---|---|---|---|
| 扫码授权地址 | `https://login.work.weixin.qq.com/wwlogin/sso/login?login_type=CorpApp&appid=<clientId>&agentid=<agentId>&redirect_uri&state` | `https://login.dingtalk.com/oauth2/auth?client_id&response_type=code&scope=openid&prompt=consent&redirect_uri&state` | `https://accounts.feishu.cn/open-apis/authen/v1/authorize?client_id&redirect_uri&state`（`lark` 为 `accounts.larksuite.com`） |
| 客户端内免登地址 | `https://open.weixin.qq.com/connect/oauth2/authorize?appid=<clientId>&redirect_uri&response_type=code&scope=snsapi_base&state&agentid#wechat_redirect` | 同扫码地址（钉钉客户端内自动授权） | 同扫码地址（飞书客户端内自动授权） |
| 授权码换身份 | `cgi-bin/gettoken` → `cgi-bin/auth/getuserinfo?code`，得 `userid`（只返回 `openid` 的是企业外人员：`not_allowed`） | `v1.0/oauth2/userAccessToken`（`authCode`）→ `v1.0/contact/users/me` 得 `unionId`、昵称、邮箱 → `topapi/user/getbyunionid` 得 `userid`（不是企业成员：`not_allowed`） | `authen/v2/oauth/token`（`code`）→ `authen/v1/user_info` 得 `user_id`、`union_id`、`open_id`、姓名、企业邮箱 |
| 外部身份（`subject`） | `userid` | `unionId` | `subjectField`（默认 `user_id`） |
| `im_user_id`（工作通知收件人） | `userid` | `userid` | `user_id` |
| 用户名 / 显示名 | `userid` 小写 / `userid` | `userid` 小写 / 昵称 | `user_id` 小写 / 姓名 |

外部身份与第 9.4.1 节的通讯录同步保持一致，同步建立的人员扫码即可登录；登录时把 `im_user_id` 写入 `platform.user_identity`（第 4.5.4 节），同步同样写入。

### 9.1.3 登录方式开关与 "至少保留一种"（ADR-423）

管理后台 "登录方式" 页（`/admin/login-methods`，第 12.11.1 节）列出全部登录方式，每种都能开关：账号密码、飞书、钉钉、企业微信（扫码登录，`platform.enterprise_app.set_use`，第 23 章 6.1.2）、单点登录（OIDC / OAuth）与 LDAP（身份源 `enabled`，`platform.idp.update`）。

**账号密码登录开关**：平台设置 `auth.password_login`（布尔，未设置 = 开启；只能经 `platform.login.password.set {on}` 修改，`platform.settings.update` 视为只读键）。`platform.login.password.get` 返回 `{on, accounts, adminAccounts, canTurnOff}`（accounts 为有本地密码、`active`、非服务账号的账号数；adminAccounts 为其中的平台管理员数（直接或经用户组绑定 `platform_admin`）；canTurnOff 为还有其他可用的登录方式、且 adminAccounts > 0，与关闭时的检查同一口径（ADR-551）。为 false 时登录方式页点关闭直接说明 "不能关闭这个登录方式" 与下一步，不先弹 "确定关闭吗"，ADR-423 补充）。关闭后：`GET /auth/idps` 返回 `"password": false`，登录页（桌面与移动端）有其他登录入口时不显示账号密码表单（一个入口都没有时仍显示，避免页面空白），在入口下方提供 "平台管理员登录"（`/login?admin=1`，显示平台账号表单与 "仅供平台管理员使用" 说明，可返回）；`POST /auth/login` 的本地账号密码登录照常校验密码（锁定、失败计数不变），**密码正确后只放行平台管理员**，其他账号返回 `403 forbidden`（"账号密码登录已关闭（仅平台管理员可用），请用登录页上的其他方式登录"）（ADR-551）；LDAP 目录账号登录（`idp` 非空）不受影响。

**至少保留一种**：关闭或删除某个登录方式前，服务端检查是否还剩可用的登录方式，没有时返回 `409 conflict`（"这是最后一个可用的登录方式，关闭后所有人都无法登录"，`hint` 说明先开启另一种方式；关闭账号密码时为 "账号密码是最后一个可用的登录方式……"）。适用于：关闭飞书 / 钉钉 / 企业微信扫码登录（`platform.enterprise_app.set_use`）、`platform.idp.update` 把提供登录的身份源停用或改为不提供登录（IM 类型 `qrLogin` 与 `inAppLogin` 都关）、`platform.idp.delete` 删除提供登录的身份源、`platform.login.password.set {on:false}`。

"可用的登录方式"为以下任一：账号密码登录开着、且存在有本地密码（`password_hash` 非空）、状态为 `active`、非服务账号的用户；或其他启用的身份源提供登录（OIDC、LDAP；IM 类型 `qrLogin` / `inAppLogin` 任一开启）。只防止把所有人锁在门外，不检查某个具体用户是否还有方式登录。关闭账号密码登录另外要求至少有一位有本地密码、`active`、非服务账号的平台管理员（`409 conflict`，提示先给平台管理员设置本地密码；ADR-551），保证外部登录方式全部失效时平台管理员仍能从 "平台管理员登录" 进入。

**兜底**：外部登录方式全部失效（如飞书应用被停用）而账号密码已关闭时，运维命令 `zeokeel user reset-password <用户名>`（第 15.2 节）在重置密码的同一事务中把 `auth.password_login` 设回开启，管理员即可用账号密码登录。

## 9.2 浏览器登录（BFF 模式）

- 浏览器不持有任何 OAuth token。登录成功后服务端创建会话，下发 Cookie：
  `__Host-zeokeel_sid=<随机 32 字节 Base64URL>; Path=/; Secure; HttpOnly; SameSite=Lax`
  （`Lax` 而非 `Strict`：从 IdP 回跳和从通知链接打开时需要携带 Cookie；CSRF 由 Origin 校验防御。）
- 会话存在 `platform.web_session`，只存 ID 的 SHA-256。
- 有效期：闲置 8 小时过期；绝对有效期 7 天。配置文件中的 `security.session_idle_timeout`、`security.session_absolute_timeout`（第 15.1.2 节）是默认值；`platform.setting` 中的同名键存在时覆盖配置文件，管理员可在平台设置中运行时调整。
- 所有改变状态的请求（非 GET）校验 `Origin` 头必须同源，否则 403。同源 = 等于站点 origin（`server.public_url`），或等于请求自身的 origin（ADR-521：协议取本连接是否 TLS，对端属于 `server.trusted_proxies` 时取 `X-Forwarded-Proto`；主机取 `Host`，可信对端时取 `X-Forwarded-Host`；同主机同端口的 `https` Origin 也视为同源，用于不传协议头的前置 TLS 代理）。站点因此可经任意地址访问（域名、服务器 IP、内网主机名、Tailscale 等前置代理）；跨站页面无法让浏览器发出的 `Host` 等于自己的 `Origin`，所以仍是有效的 CSRF 防御。`/api/*`（含 GET 带了 Origin 的情况）、`/auth/*` 与 `/mcp/*` 使用同一规则（`httpx.SameOrigin`）。
- **纯 HTTP 访问的会话 Cookie（ADR-521）：** 浏览器只在安全上下文（https、localhost / 回环地址）接受 `__Host-` 与 `Secure`。`server.public_url` 为 `http` 的站点经非回环地址纯 HTTP 访问（如 `http://192.168.1.20`）时，会话与 TOTP 第二步 Cookie 改用不带前缀、不带 `Secure` 的同名 Cookie（`zeokeel_sid` / `zeokeel_mfa`，其余属性相同）；安全上下文的请求只读 `__Host-` Cookie，不带前缀的 Cookie 在 https 下一律忽略（它可以被纯 HTTP 响应种入）。`public_url` 为 `https` 的站点不降级：经其他地址的纯 HTTP 访问不能登录，应使用 https 地址。
- 登出：删除会话，清除 Cookie。管理员可以强制下线某用户的全部会话（`platform.user.revoke_sessions`）。
- **登录设备（ADR-292）：** 员工在 "我的 → 安全设置" 的 "登录设备" 卡片查看本人未过期的会话（浏览器 / 系统由 User-Agent 解析、IP 标内网 / 公网、登录时间与方式、最近活动，当前设备带标签），可下线单个会话（`platform.me.session.revoke`，当前会话除外）或 "退出其他所有设备"（`platform.me.session.revoke_others`）；管理员在用户管理的 "登录设备" 抽屉查看（`platform.user.session.list`）并逐个下线（`platform.user.session.revoke`）或全部下线（`revoke_sessions`）。会话对外句柄为 `hex(SHA-256("sid:" ‖ id_hash))` 前 24 位；当前会话由 `Principal.SessionHash`（仅界面通道）判定。下线即删除会话行并发 `auth_revoked`，各实例缓存立即失效。
- 用户被停用（`status = 'disabled'`）时：删除其全部会话，吊销其全部刷新令牌；已签发的 access token 由第 9.3.4 节的用户状态检查拒绝。
- 会话校验结果可在进程内缓存最多 5 秒（ADR-251，性能）：`auth_revoked`、登出、重新认证、改密码立即失效本实例缓存；其它实例最多滞后 5 秒。

### 9.2.1 本地登录

1. `POST /auth/login`：用户名 + 密码。**15 分钟窗口内**失败 5 次后锁定 15 分钟，只按用户名计数，计数存在 `platform.login_failure`（键为 `user:<小写用户名>`；`window_start` 早于 15 分钟时计数从 1 重新开始，第 4.5.4 节）。锁定期间返回与密码错误相同的响应，不泄露账号是否存在。
2. 启用 TOTP 或注册了 WebAuthn 凭据的用户：返回 `{"status":"mfa_required","methods":[…]}`（`totp`、`webauthn`，按此顺序列出可用的方式）并下发 MFA 临时 Cookie（用途 `auth_mfa`，第 4.4 节），再 `POST /auth/mfa`（TOTP 验证码 `code` 或恢复码 `recoveryCode`）或完成 WebAuthn 第二步（第 9.2.3 节）。第二步失败同样计入失败计数。TOTP 验证码允许前后各 1 个时间步（30 秒）的偏差，但每个时间步只能用一次：登录与重新认证成功时把匹配的时间步原子写入 `users.totp_last_step`，不大于它的时间步一律拒绝（防重放，ADR-523）。
3. 成功：清除该用户名的失败计数，创建会话，`auth_methods = ["pwd"]`、`["pwd","totp"]`（恢复码同样记为 `totp`）或 `["pwd","webauthn"]`，`auth_time = now()`。

**登录限流**（第 16.1 节）：与上面按用户名的锁定并存，`/auth/*` 中的认证端点（登录、MFA、重新认证、TOTP 设置、OIDC 发起与回调、WebAuthn 仪式；不含 `GET /auth/session` 与登出）按客户端 IP 共用一个令牌桶：进程内计数（多实例各自计数），默认每 3 秒补充 1 次（20 次/分钟）、突发 30。客户端 IP 为 TCP 对端地址；对端属于 `server.trusted_proxies` 时取 `X-Forwarded-For` 中从右往左第一个不可信地址。超出时返回 `429 rate_limited`（带 `retryAfterMs` 与 `Retry-After`）。锁定防止针对单个账号的猜测，限流防止单个来源对大量账号的猜测。

**TOTP 注册与恢复码**（均要求会话 `auth_time` 在 `security.reauth_window` 内，否则返回 `403 forbidden`，`details.reauthRequired = true`）：

| 端点 | 说明 |
|---|---|
| `POST /auth/totp/setup` | 生成新种子（SHA-1、6 位、30 秒），返回 `{secret, otpauthUrl, enrollToken}`；`enrollToken` 用途 `totp_enroll`，10 分钟（第 4.4 节）。已启用时 `409 conflict` |
| `POST /auth/totp/enable` | `{enrollToken, code}`：令牌无效、过期或不属于当前用户 → `400 invalid_input`；验证码错误 → `422 validation_failed`；成功后写入 `users.totp_secret` 并返回 10 个恢复码（只显示这一次） |
| `POST /auth/totp/disable` | 停用 TOTP（同时删除恢复码） |
| `POST /auth/password` | 修改本人密码（ADR-120）：`{currentPassword, newPassword}`。当前密码即本次的重新认证，错误时 `422 validation_failed`（`field = currentPassword`）并计入第 9.2.1 节的失败计数；新密码按密码策略校验（`security.password_policy.minLength` 只能提高默认的 10 位，不得与用户名相同，`422`）；没有本地密码的账号（单点登录、目录账号）与服务账号 `409 conflict`。成功后删除本人的其他会话，当前会话保留并刷新 `auth_time`。`GET /auth/session` 的 `localPassword` 表示能否修改（界面据此显示入口） |
| `POST /auth/totp/recovery-codes` | 重新生成 10 个恢复码，旧码全部失效；未启用 TOTP 时 `409 conflict` |

恢复码形如 `abcde-fghij`（50 位随机数），比较时忽略大小写、空格与连字符；只存 SHA-256，与种子一起保存在 `users.totp_secret` 的加密 JSON 中（第 4.5.4 节），每个只能使用一次。`GET /auth/session` 返回 `totpEnabled` 与 `recoveryCodesRemaining`。

密码策略（`platform.setting`）：最少 10 位；不得与用户名相同；不强制定期更换。

### 9.2.2 OIDC 登录

- 授权码 + PKCE（S256），`state` 和 `nonce` 存在签名的临时 Cookie 中（5 分钟）。
- 使用 `coreos/go-oidc` 校验 ID Token。
- 用户映射：`(idp_id, sub)` → `platform.user_identity`；首次登录按第 9.1 节的规则关联或创建。
- 成功：创建会话，`auth_methods = ["oidc"]`，`auth_time` 取 ID Token 的 `auth_time`（缺失时取当前时间）。
- 端点：`GET /auth/idps` 列出启用的 IdP（`{items:[{id,name,kind,loginUrl}]}`，不返回配置；企业微信、钉钉、飞书另有 `inApp`、`inAppUrl`、`uaHint`，开启扫码时才有 `loginUrl`，第 9.2.5 节）；`GET /auth/oidc/{idp}/login?returnTo=` 发起登录；`GET /auth/oidc/{idp}/reauth?returnTo=` 发起重新认证（第 9.2.4 节）；`GET /auth/oidc/{idp}/callback` 为回调地址（在 IdP 登记的 `redirect_uri` = `<public_url>/auth/oidc/<idp_id>/callback`）。IdP 不存在或停用返回 404。
- 上游的发现文档、JWKS、令牌与 UserInfo 请求都经过出站客户端（第 16.6 节）。
- 发起登录时连不上 IdP（地址、证书、发现文档有问题）：重定向到登录页 `?error=idp_unavailable`，重新认证时回到确认页 `?reauth_error=idp_unavailable`，不输出 JSON（ADR-550）。
- 回调失败时重定向到登录页 `?error=<原因>`：`access_denied`（IdP 返回错误）、`not_allowed`（不能映射为可登录用户，第 9.1 节）、`oidc_failed`（state Cookie 缺失 / 过期 / 被篡改 / 属于其他 IdP、`state` 或 `nonce` 不符、令牌交换失败、ID Token 校验失败等）。登录后回到 `returnTo`（只允许站内相对路径）。

### 9.2.3 WebAuthn（P1）

- 可作为第二因素，或作为免密登录。
- 可用于重新认证（第 9.2.4 节）。
- 依赖方 ID = `server.public_url` 的主机名，允许的 origin = 站点 origin。用户句柄为用户 UUID 的 16 字节。
- 仪式：`POST /auth/webauthn/{ceremony}/begin` 返回 creation / request options，并把 SessionData 写入签名的临时 Cookie `__Host-zeokeel_wa`（用途 `webauthn_state`，5 分钟，第 4.4 节）；`POST /auth/webauthn/{ceremony}/finish` 提交 `{credential, name?, returnTo?}`。状态 Cookie 的仪式类型必须与路径一致。

| `ceremony` | 前提 | 用户验证 | 结果 |
|---|---|---|---|
| `register` | 浏览器会话，`auth_time` 在重新认证窗口内（否则 403 `reauthRequired`） | preferred（可发现凭据 preferred） | 写入 `webauthn_credential`（含 flags、AAGUID、transports）；同一凭据重复注册 `409` |
| `login` | 无（可发现凭据，免密登录） | required | 创建会话，`auth_methods = ["webauthn"]` |
| `mfa` | 密码已校验的 MFA 临时 Cookie | discouraged（只证明持有） | 创建会话，`auth_methods = ["pwd","webauthn"]` |
| `reauth` | 浏览器会话 | required | 更新当前会话 `auth_time = now()`、`auth_methods = ["webauthn"]` |

- 校验失败（签名、challenge、origin、用户验证、凭据不属于该用户、用户停用或为服务用户）一律返回 `401`。签名计数回退（疑似克隆）时拒绝。断言中的 BE 标志必须与注册时一致（`flags` 未知的旧凭据除外，第 4.5.4 节）。每次断言后更新 `sign_count`、`flags`、`last_used_at`。
- 凭据列表与删除由 `platform.auth.webauthn.*` 能力提供（只在界面暴露，第 10.12 节），实现为 `auth.ListWebAuthnCredentials` / `DeleteWebAuthnCredential`。

### 9.2.4 重新认证（P0）

以下操作要求重新认证：`Reauth = true`（即 `Risk = critical`，第 10.1.2 节）的能力的确认页（第 10.6.3 节）；修改本人密码、TOTP 等安全设置。它们要求会话的 `auth_time` 在 `security.reauth_window`（默认 5 分钟）内；不满足时先重新认证：

| 用户类型 | 方式 |
|---|---|
| 本地用户 | 输入密码；启用 TOTP 时另输入 TOTP 或恢复码（`POST /auth/reauth`）。失败计入第 9.2.1 节的失败计数 |
| LDAP 用户（无本地密码，P1 起） | 同本地用户，密码以该用户关联的、启用的 LDAP IdP 绑定校验 |
| 企业微信、钉钉、飞书用户（P1） | 跳转扫码（第 9.2.5 节）；回调的外部身份必须与会话用户的身份一致 |
| OIDC 用户 | 跳转到该 IdP 重新认证，授权请求带 `prompt=login&max_age=0`；回调时校验 ID Token 的 `sub` 与会话用户的身份一致，且 `auth_time` 不早于发起重新认证的时间，否则失败（`auth_time` 缺失为 `no_auth_time`，早于发起时间为 `stale`；缺失时不放宽，ADR-550） |
| 已注册 WebAuthn 凭据的用户（P1 起） | 完成一次 WebAuthn 断言（需要用户验证，`userVerification: required`） |

- 成功后更新当前会话的 `auth_time = now()`（OIDC 为 ID Token 的 `auth_time`）和 `auth_methods`（本次使用的方式），不创建新会话。
- 重新认证完成后回到发起页面（只允许站内相对路径，防止开放重定向）。
- 可用方式由 `GET /auth/session` 的 `reauth: {password, webauthn, idps: [{id, name, kind, url}]}` 给出（ADR-089）：`password` 为有本地密码或关联了启用的 LDAP 身份；`webauthn` 为已注册通行密钥（ADR-550，控制台与移动端确认页据此显示 "用通行密钥验证"（移动端 ADR-551），单点登录用户在 IdP 不返回 `auth_time` 时可以用它）；`idps` 为用户有外部身份、启用的 OIDC 身份源与开启扫码的企业微信 / 钉钉 / 飞书身份源，`url` 为发起地址（`/auth/oidc|im/{idp}/reauth`）。确认页（控制台与移动端）据此显示密码表单与 "通过 xx 重新验证" 按钮，跳转时 `returnTo` 为确认页地址；回调失败时带 `?reauth_error=` 回到确认页并提示。
- 服务账号和 `system` 用户没有浏览器会话，不能重新认证；需要重新认证的操作对它们返回 `confirmation_unavailable`（第 10.6.1 节）。

### 9.2.5 企业微信、钉钉、飞书登录（P1，ADR-083）

- 端点：`GET /auth/im/{idp}/login?returnTo=&mode=qr|inapp`（默认 `qr`）发起登录，`GET /auth/im/{idp}/reauth?returnTo=` 发起重新认证，`GET /auth/im/{idp}/callback` 为回调地址（在厂商后台登记 `<public_url>/auth/im/<idp_id>/callback`，可信域名 / 网页授权域名为 `public_url` 的主机）。IdP 不存在、停用或不是这三种类型返回 404；对应方式（`qrLogin` / `inAppLogin`）关闭时返回 403。三个端点与其他 `/auth/*` 一样按来源 IP 限流。
- 不加载厂商 JSAPI 或扫码嵌入脚本：扫码与客户端内免登都是整页跳转到第 9.1.2 节的授权地址。`state` 存在签名的临时 Cookie `__Host-zeokeel_im`（用途 `im_state`，5 分钟，含 IdP、方式、`returnTo`，重新认证时另含会话与发起时间）；回调核对 `state` 与 IdP，接受 `code`（企业微信、飞书）或 `authCode`（钉钉）。
- 用户映射、首次登录关联与创建同第 9.1 节（`(idp_id, subject)` → `platform.user_identity`）；成功创建会话，`auth_methods = ["im"]`，`auth_time` 为当前时间。
- `GET /auth/idps` 的 IM 项：`loginUrl`（`qrLogin` 开启时，`/auth/im/<id>/login`）、`inApp`（`inAppLogin`）、`inAppUrl`（`/auth/im/<id>/login?mode=inapp`）、`uaHint`（客户端 User-Agent 标识：企业微信 `wxwork`、钉钉 `dingtalk`、飞书 `lark`）。登录页显示 "企业微信 / 钉钉 / 飞书扫码登录" 按钮；User-Agent 含 `uaHint` 时自动跳转 `inAppUrl`（第 12.6 节）。
- 回调失败时重定向到登录页 `?error=<原因>`：`access_denied`（用户取消授权）、`not_allowed`（不是企业成员，或按第 9.1 节不能映射为可登录用户）、`im_failed`（state Cookie 缺失 / 过期 / 被篡改、厂商接口错误等）。登录页按原因显示业务提示。
- 重新认证（第 9.2.4 节）：已关联该 IdP 的用户可跳转扫码；回调的外部身份必须与会话用户已有的身份一致，否则 `im_failed`。厂商不提供 "强制重新输入凭据"，因此 IM 重新认证只证明 "此刻持有已登录的 IM 客户端"。确认页按 `/auth/session` 的 `reauth.idps` 提供入口（第 9.2.4 节，ADR-089）。
- 上游请求都经过出站客户端（第 16.6 节）。

## 9.3 OAuth 2.1 授权服务器

基于 `zitadel/oidc/v3` 的 `op` 包实现。平台同时是授权服务器（AS）和资源服务器（RS）。

zitadel/oidc **不提供**以下功能，由平台在其 `Storage` 实现和 `/oauth/*` 外层中间件中自研：

- RFC 8707 `resource` 参数（授权、令牌、刷新请求都要处理；由 `Storage.GetAudience()` 返回校验后的资源）；
- CIMD 元数据文档的拉取、校验与缓存（9.3.3）；
- 动态客户端注册端点（9.3.1）；
- 刷新令牌族（`family_id`）与重用检测；
- 对机密客户端强制 PKCE、拒绝 `plain` 和缺省的 `code_challenge_method`（zitadel 只对公共客户端强制 PKCE，且接受 `plain`）。

### 9.3.1 端点

| 端点 | 说明 |
|---|---|
| `/.well-known/oauth-authorization-server` | AS 元数据（RFC 8414） |
| `/.well-known/openid-configuration` | 同上（OIDC 兼容） |
| `/.well-known/oauth-protected-resource/mcp` | 聚合端点 `/mcp` 的 PRM（P2，第 10.10.2 节）：`scopes_supported` 同平台端点；授权与令牌请求以 `resource=<base>/mcp` 申请时，scope 可为 `platform:*` 与任意格式合法的 `app:<key>:read|write|admin`（不检查应用是否存在，调用时按能力检查） |
| `/.well-known/oauth-protected-resource/mcp/platform` | 平台端点的 Protected Resource Metadata（RFC 9728） |
| `/.well-known/oauth-protected-resource/mcp/apps/{app}` | 应用端点的 PRM |
| `/oauth/authorize` | 授权端点 |
| `/oauth/token` | 令牌端点 |
| `/oauth/register` | 动态客户端注册（RFC 7591，P1，默认关闭）。DCR 在 MCP 2026-07-28 中已标为弃用，仅为兼容旧客户端保留；新客户端应使用 CIMD；后续版本可删除。开关为 `platform.setting` 键 `oauth.dcr_enabled`（JSON 布尔，默认 `false`）：关闭时返回 404，AS 元数据不声明 `registration_endpoint`。按客户端 IP 限流（与第 9.2.1 节相同的进程内令牌桶，20 次/分钟、突发 30），超出返回 `429` 与 `Retry-After`。注册的客户端 `kind = registered`，只允许 `grant_types` ⊆ {`authorization_code`, `refresh_token`}、`response_types = ["code"]`，`redirect_uris` 只能是 `https://` 或本机回环 `http://`（不含 fragment）；`token_endpoint_auth_method` 为 `none`、`client_secret_basic`（默认）、`client_secret_post` 或 `private_key_jwt`（须带 `jwks` 或 `jwks_uri`）。不支持 RFC 7592 管理接口 |
| `/oauth/revoke` | 吊销（RFC 7009） |
| `/oauth/jwks` | 公钥 |
| `/consent/{id}` | 授权确认页（前端页面，第 9.3.6 节；不在 `/oauth/*` 下） |

- AS 元数据必须包含：`code_challenge_methods_supported: ["S256"]`、`client_id_metadata_document_supported: true`、`authorization_response_iss_parameter_supported: true`；OIDC Discovery 文档同样包含 `code_challenge_methods_supported`。
- 授权响应（成功和错误）都带 `iss` 参数（RFC 9207；zitadel v3.54+ 通过 `AuthorizationResponseIssParameterSupported` 配置开启）。

### 9.3.2 授权类型

| 类型 | 用途 | 规则 |
|---|---|---|
| `authorization_code` + PKCE | MCP 客户端代表用户 | PKCE 对**所有**客户端（含机密客户端）必须，只接受 `S256`；缺少 `code_challenge`、`code_challenge_method` 缺省或为 `plain` 的授权请求被拒绝（`invalid_request`）。授权码 60 秒有效、只能使用一次 |
| `refresh_token` | | 每次刷新都轮换；检测到旧令牌被重用时，吊销整个令牌族（`family_id`） |
| `client_credentials` | 服务账号 | 只允许 `kind = service` 的客户端。客户端认证推荐 `private_key_jwt`（RFC 7523，断言的 `aud` = AS 的 issuer），也支持 `client_secret_basic`。对应 MCP 扩展 `io.modelcontextprotocol/oauth-client-credentials`，在 `server/discover` 结果的 `capabilities.extensions` 中声明。private_key_jwt 规则见下 |

**private_key_jwt（RFC 7523）：** 适用于登记了该方式的 `service`、`registered` 客户端以及声明了该方式的 CIMD 客户端（令牌端点与吊销端点相同）。

- 断言签名算法：ES256/384/512、RS256、PS256、EdDSA（不接受 `none` 与 HMAC）；公钥来自客户端登记的 `jwks`（内联）或 `jwks_uri`（经出站客户端拉取，缓存 5 分钟；断言的 `kid` 未知时重新拉取，两次拉取至少间隔 10 秒）。只接受公钥：EC P-256/384/521、RSA ≥ 2048 位、Ed25519。
- `iss` = `sub` = `client_id`（请求中带 `client_id` 时必须一致）；`aud` 包含 AS 的 issuer；`exp` 必须存在且不晚于当前时间 + 5 分钟（允许 30 秒时钟偏差）；`jti` 必须存在且未使用过——防重放借用 `platform.idempotency`（第 4.5.6 节）。
- 登记了 private_key_jwt 的客户端不能用密钥认证；未登记的客户端不能用断言。任何失败返回 `401 invalid_client`。
- AS 元数据声明 `token_endpoint_auth_methods_supported: ["none","client_secret_basic","client_secret_post","private_key_jwt"]` 与 `token_endpoint_auth_signing_alg_values_supported`（吊销端点同）。

### 9.3.3 客户端类型

| kind | 登记方式 | 说明 |
|---|---|---|
| `first_party` | 内置 | `web-console`（BFF 内部使用） |
| `cimd` | 自动 | Client ID Metadata Document：`client_id` 是一个 HTTPS URL，AS 拉取并缓存其元数据，规则见下 |
| `registered` | 管理员手工登记，或动态注册（P1，已弃用，见 9.3.1） | |
| `service` | 管理员登记 | 机密客户端；`client_secret` 只在创建时显示一次，或登记 JWKS（`private_key_jwt`） |

CIMD 规则：

- 拉取遵守第 16.6 节的出站请求规则（协议、重定向次数、超时与大小限制）；CIMD 的 `client_id` 本身必须是 `https://` URL（见上文）。
- 元数据按 HTTP 缓存头（`Cache-Control`、`Expires`）缓存，上限 24 小时；无缓存头时缓存 24 小时；拉取失败时使用未过期的缓存，否则拒绝授权。
- 校验：文档中的 `client_id` 必须与 URL **完全一致**（逐字节比较）；`redirect_uris` 必须存在，授权请求的 `redirect_uri` 必须与其中一项完全一致；文档不得声明 `client_secret` 类认证方式（CIMD 客户端是公共客户端，`token_endpoint_auth_method` 只能为 `none` 或 `private_key_jwt`）。
- 授权确认页显示：`client_name`、`client_id` 的域名、`redirect_uri` 的主机名；当全部 `redirect_uris` 都是 localhost（`localhost`、`127.0.0.1`、`[::1]`）回调时额外显示警告（"该客户端运行在本机，无法验证其发布者"）。
- 允许的 CIMD 域名白名单存在 `platform.setting`（键 `oauth.cimd_allowed_domains`，默认为空 = 允许全部，P0）；不在白名单中的 `client_id` 拒绝授权。

### 9.3.4 资源与受众

- 每个 MCP 端点是一个独立的资源，`resource` 标识符就是端点的完整 URL，例如 `https://zeokeel.example.com/mcp/apps/crm`。
- 客户端在授权请求和令牌请求（含刷新请求）中带 `resource` 参数（RFC 8707）；AS 只接受本平台已存在的端点，签发的 access token 的 `aud` 等于该资源。
- **归一化：** 比较前对 `resource` 和请求 URL 做相同的归一化——scheme 和 host 转为小写、去掉默认端口、去掉末尾斜杠；路径大小写敏感。令牌中的 `aud` 存归一化后的值。
- RS 校验：`aud` 必须**完全等于**当前请求端点 URL 的归一化值。
- 每个端点的 PRM 中：`resource` = 端点 URL；`authorization_servers` = 平台 AS；`scopes_supported` = 该端点适用的 scope（第 8.2 节）：平台端点为 `["platform:read", "platform:write", "platform:admin", "offline_access"]`，应用端点为 `["app:<key>:read", "app:<key>:write", "app:<key>:admin", "offline_access"]`；聚合端点 `/mcp`（P2）同平台端点（另可申请任意 `app:<key>:*`，第 10.10.2 节）。
- 未认证的请求返回 `401`，`WWW-Authenticate: Bearer resource_metadata="<PRM URL>", scope="<该端点的基础 scope>"`（平台端点与聚合端点为 `platform:read`，应用端点为 `app:<key>:read`）。
- scope 不足返回 `403`，`WWW-Authenticate: Bearer error="insufficient_scope", scope="<当前操作所需全部 scope>", resource_metadata="<PRM URL>"`（与第 10.9.4 节相同）。
- RS 对每个请求另外校验（任一不满足返回 `401`，`error="invalid_token"`）：
  - `sub` 对应用户 `status = 'active'`（按用户缓存，≤ 60 秒）；
  - 客户端 `platform.oauth_client.status = 'active'`（缓存 ≤ 60 秒）。
- 撤销授权（`platform.consent.revoke`）、吊销客户端（`platform.oauth.client.revoke`）、停用用户时：吊销对应的刷新令牌，并 `NOTIFY zeokeel_events`（`{"type":"auth_revoked",...}`）使各实例的上述缓存失效。平台**不**维护 access token 吊销列表，也不在每次请求时检查授权（consent）：撤销授权后，已签发的 access token 最多 10 分钟内（其有效期）自然失效；停用用户时由上面的用户状态检查在缓存过期后（≤ 60 秒）拒绝。部署文档必须写明这一点。

### 9.3.5 令牌

| 令牌 | 格式 | 有效期 | 存储 |
|---|---|---|---|
| access token | JWT，ES256 签名，`kid` 指向 `signing_key` | 10 分钟 | 不存储；不单独吊销，撤销授权后最多 10 分钟内自然失效（9.3.4） |
| refresh token | 随机 32 字节 | 30 天（闲置 7 天失效） | `oauth_grant` 中存 SHA-256 |
| 授权码 | 随机 32 字节 | 60 秒 | 同上 |

access token 声明：`iss`、`sub`（用户 ID）、`aud`、`exp`、`iat`、`jti`、`client_id`、`scope`、`auth_time`（取 `oauth_grant.auth_time`：授权码签发时为会话的 `auth_time`，刷新时沿用，不改为刷新时间）。

**授权请求与授权码的存储（第 4.5.4 节）：** `/oauth/authorize` 校验参数后写入 `platform.oauth_auth_request`（客户端、`redirect_uri`、scope、resource、`state`、`code_challenge`、`nonce`，有效期 10 分钟），需要同意时重定向到 `/consent/{id}`；用户登录后填入 `user_id`。签发授权码时把 `redirect_uri`、`nonce`、`auth_time`、PKCE challenge 写入 `oauth_grant`，并删除授权请求行。令牌端点兑换授权码时 `redirect_uri` 必须与 `oauth_grant.redirect_uri` 逐字节相同。

签名密钥每 90 天轮换：新密钥生成后立即用于签名，旧密钥保留 `retiring` 状态 24 小时用于校验。

### 9.3.6 授权确认页

- 路由 `/consent/:id`（前端页面，数据通过能力加载：`platform.consent.get` 读取 `platform.oauth_auth_request` 中 `id` 对应、未过期且 `user_id` = 当前会话用户的行；同意 / 拒绝通过 `platform.consent.decide`，该能力只在界面暴露，第 10.12 节）。
- MCP 客户端首次授权时，用户在该页面看到：客户端名称、来源（CIMD 的 `client_id` 域名与 `redirect_uri` 主机名，9.3.3）、请求的端点、scope 的中文说明。
- 要求浏览器会话；授权请求属于当前会话用户。
- 用户同意后写入 `oauth_consent`；同一客户端、同一资源、scope 不扩大时不再询问。
- 用户可以在 "我的授权" 中查看和撤销；撤销会吊销该客户端对该资源的全部刷新令牌，并按第 9.3.4 节使未过期的 access token 失效。

## 9.4 组织同步（P1）

- OIDC：IdP 不提供组织接口时，只同步用户基本信息（登录时）。
- 企业微信、钉钉、飞书：通过各自的通讯录 API 同步部门和人员（每个平台一个适配器，飞书见 ADR-085）。同步配置存在该 IdP 的 `platform.idp.sync`（`provider`、`enabled`、`schedule`、企业微信的 `corpId`、可选 `rootDepartment`）；调用通讯录 API 的凭据沿用该 IdP 的 `config.clientId` 与加密保存的 `secret`，不另存同步密钥。IdP 为 `kind = wecom | dingtalk | feishu`（第 9.1.2 节）时 `provider` 必须与 `kind` 相同，密钥取 `contact`（未设置时 `app`），企业微信的 `corpId` 缺省取 `config.clientId`；以 `kind = oidc` 接入企业微信、钉钉的旧配置继续有效。`sync` 另有（各提供方通用）：`handoverTo`（`manager` | `none`，默认 `none`：同步检测到人员离职时是否自动以其直属上级为接收人发起离职交接，第 9.7 节，ADR-076）与 `managerFrom`（`explicit` | `deptLeader`，默认 `explicit`：`deptLeader` 时外部目录未给出直属上级的人员取主部门负责人，本人即负责人或部门无负责人时沿上级部门向上找，ADR-070）。
- LDAP / AD（ADR-078）：按 IdP 的 base DN 与 `syncUserFilter` 分页同步人员；部门按 `departmentFrom` 取 OU 树、部门属性或组；上级、部门负责人按 DN 解析（第 9.4.1 节）。
- 同步规则：外部系统为准；平台中手工创建的部门和人员不受影响；外部删除的用户在平台中设为 `disabled`（不删除，保留审计关联；按第 9.2 节吊销会话与令牌）。
- 同步是后台任务，默认每天 02:00，可手工触发；每次同步记录差异报告。

### 9.4.1 适配器（`internal/platform/orgsync`，M4）

每个提供方实现 `platform.DirectorySource`，出站 HTTP 一律经 `internal/outbound`（第 16.6 节；通讯录列表类响应上限 16 MB）。凭据沿用该 IdP 的 `clientId` 与加密保存的 secret（`platform.IdPCredentials`）。API 返回非 0 错误码、HTTP 非 2xx 或网络错误时本次同步失败（任务按第 11.1 节重试），**不写入任何数据**。

| 项目 | 企业微信（`wecom`） | 钉钉（`dingtalk`） | 飞书（`feishu`，ADR-085） |
|---|---|---|---|
| 令牌 | `GET https://qyapi.weixin.qq.com/cgi-bin/gettoken?corpid=<sync.corpId>&corpsecret=<secret>`（`clientId` 不用） | `POST https://api.dingtalk.com/v1.0/oauth2/accessToken`，`{"appKey": <clientId>, "appSecret": <secret>}` | `POST https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal`，`{"app_id": <clientId>, "app_secret": <secret>}`（`domain = lark` 时为 `open.larksuite.com`） |
| 部门 | `GET /cgi-bin/department/list?id=<rootDepartment>`（为空时不带 `id`，返回全部）；`department_leader` 为负责人 | 自 `rootDepartment`（默认 `1`）广度优先：`POST oapi.dingtalk.com/topapi/v2/department/get` 取名称、上级、`order`、`dept_manager_userid_list`（取第一个为负责人），`/topapi/v2/department/listsubid` 取下级 | 自 `rootDepartment`（默认 `0` 即根部门，根部门本身不建为平台部门；非 `0` 时 `GET /contact/v3/departments/<id>` 取它并建为顶级部门）广度优先 `GET /open-apis/contact/v3/departments/<id>/children`（`department_id_type = open_department_id`，`page_token` 分页）；`leader_user_id` 为负责人 |
| 人员 | 对每个部门 `GET /cgi-bin/user/list?department_id=<id>`，按 `userid` 去重 | 对每个部门 `POST /topapi/v2/user/list`（`cursor` 分页，`size = 100`），按 `userid` 去重 | 对根部门与每个部门 `GET /contact/v3/users/find_by_department`（`page_token` 分页），按 `user_id` 去重 |
| subject（写入 `user_identity.subject`，必须与登录时的外部身份一致） | `userid` | `unionid`（同一企业内稳定、跨应用不变；`userid` 登录侧取不到，`openId` 每个应用不同） | `subjectField`（默认 `user_id`，与登录一致） |
| 用户名 | `userid` 转小写 | `userid` 转小写 | `user_id` 转小写 |
| 主部门 | `main_department`（缺失时取 `department` 的第一个） | `dept_id_list` 的第一个 | `department_ids` 中第一个在同步范围内的部门 |
| 职务 | `position`（每个成员关系相同） | `title` | `job_title` |
| 直属上级 | `direct_leader` 的第一个 | `manager_userid`（列表接口未返回时为空） | `leader_user_id` |
| 在职 | `status` ∈ {1 已激活, 4 未激活} 为在职；2 已禁用、5 已退出视为离职 | 列表中出现即在职；离职人员从通讯录中消失 | `status.is_resigned` 与 `status.is_frozen` 都为 false 时在职；从通讯录消失同样视为离职 |
| 部门编码（`department.code`） | `wecom:<部门 id>` | `dingtalk:<dept_id>` | `feishu:<open_department_id>` |
| `im_user_id`（工作通知收件人，第 4.5.4 节） | `userid` | `userid` | `user_id` |

三家适配器都给出 `DirectoryUser.IMUserID`；同步在设置直属上级之后，对在职且有 `IMUserID` 的同步人员写入 `platform.user_identity.im_user_id`（只在变化时写，`platform.Service.SyncSetIMUserIDs`）。

**LDAP / AD（`ldap`，ADR-078）：** 适配器 `orgsync.LDAP` 使用 `go-ldap/v3`，连接策略与 LDAP 登录相同（`ldaps://` 或 StartTLS、TLS 1.2 起、10 秒超时、服务账号绑定，密码为 IdP 的加密 `secret`，只在任务内存中使用）；LDAP 是内网目录连接，不经 `internal/outbound`（第 16.6 节例外条款）。

| 项目 | 规则 |
|---|---|
| 人员 | 以 `syncUserFilter` 在 base DN（配置了 `sync.rootDepartment` 时为该 DN）下子树搜索，分页 `pageSize`；subject 取 `attributes.subject`（与登录一致：`dn`、`objectGUID` / `objectSid` 存为十六进制），缺少标识的条目跳过；用户名取 `attributes.username` 转小写；手机取 `mobile`，没有时取 `telephoneNumber` |
| 在职 | `userAccountControl` 0x2（AD 禁用）、`nsAccountLock = true` 或 `attributes.disabled` 为真时视为离职；从搜索结果中消失的同样视为离职 |
| 部门（`ou`） | 搜索 `(objectClass=organizationalUnit)` 得到全部 OU（含没有人员的 OU；人员 DN 中出现而搜索未返回的 OU 同样补入）；上级为最近的上层 OU；人员属于其 DN 中最近的 OU；编码 `ldap:<小写规范化的 OU DN>` |
| 部门（`attribute`） | 取人员的部门属性值，扁平；编码 `ldap:attr:<值>` |
| 部门（`group`） | 搜索 `groupFilter`，成员（`member` / `uniqueMember`）中的组为下级部门（取第一个包含它的组为上级），成员中的人员为该部门成员；人员属于多个组时按编码排序第一个为主部门；编码 `ldap:<小写组 DN>` |
| 直属上级 / 负责人 | `attributes.manager` / `attributes.leader`（OU、组上的 `managedBy`）的 DN 解析为同步范围内的人员，否则置空 |
| 职务与岗位 | 职务取 `attributes.title`；`positionMap` 中有映射时另给出岗位编码（`DirectoryMembership.PositionCode`）；配置了非空 `positionMap` 时目录标记 `Directory.PositionsMapped` |

- **登录与同步的外部身份一致：** OIDC 登录的外部身份默认取 ID Token 的 `sub`；IdP 配置的 `claims.subject`（默认 `sub`）可改为其他声明（ID Token 与 UserInfo 合并后读取，缺失时登录失败）。`kind = wecom | dingtalk | feishu` 的登录适配器（第 9.1.2 节）直接取与上表相同的外部身份，无需配置；仍以 `kind = oidc` 接入企业微信、钉钉的旧配置：企业微信的 `sub` 即 `userid`，保持默认；钉钉的 `sub` 不保证是 `unionId`，必须把 `claims.subject` 设为承载 unionId 的声明（如 `unionid`，必要时开启 `use_userinfo`），否则同步建立的身份与登录对不上（表现为登录时按第 9.1 节重新关联或新建用户）。
- 只同步 `rootDepartment` 及其下级时，成员关系只保留在同步范围内的部门；同步根部门在平台中作为顶级部门（`parent_id` 为空）。
- 负责人、直属上级引用的人员不在同步范围内时置空。

### 9.4.2 写入规则

同步按 "外部系统为准" 写入平台，归属判定如下：

- **部门归属**：`code` 以 `<provider>:` 开头的部门属于该提供方的同步（同一提供方同时只能有一个 IdP 启用组织同步，`platform.idp.create` / `update` 校验）；其余部门（含 `code` 为空的手工部门）同步不读不写。
- **人员归属**：`platform.user_identity` 中 `(idp_id, subject)` 关联到该 IdP 的用户；其余用户不受影响。
- 写入顺序：① 部门按树自上而下新建或更新（名称、上级、排序；已归档的重新出现时恢复为 `active`）；② 人员新建或更新（显示名、email、手机、成员关系），离职或从通讯录消失的设为 `disabled` 并吊销会话与令牌（第 9.2 节），曾被停用而外部重新在职的恢复为 `active`；③ 设置直属上级与部门负责人；④ 外部已不存在的同步部门自下而上归档（`archived`，不删除）。
- 用户名在创建后不随外部变化（避免与已有账号冲突）；`is_service` 用户、`system` 用户永远不会被关联或修改。
- **岗位（ADR-079）：** 只有目录标记 `PositionsMapped`（LDAP 配置了非空 `positionMap`）时才写岗位：在 ③ 之后对每个在职同步人员，按成员关系的 `PositionCode` 组装岗位（任职部门为对应的同步部门，主部门的岗位为主岗位），整体替换 `platform.user_position` 并维护 `users.level`（`platform.Service.SyncSetUserPositions`）。编码不存在的岗位自动新建（名称取编码、职级 0）；已归档岗位的编码跳过；职务都未映射的人员岗位被清空；与现状相同时不写入、不写审计；审计 `platform.user.set_positions`，`source = org_sync`。未配置映射时同步不读不写岗位，手工维护的岗位保留。
- 成员关系：同步部门的成员关系完全以外部为准；用户在手工部门中的成员关系保留，外部有主部门时手工部门的 `is_primary` 置为 false。
- **冲突**：新建人员时用户名或 email 与已有用户冲突（唯一索引）不自动关联（关联已有账号只按第 9.1 节的登录规则进行），跳过该人员并在差异报告 `errors` 中记录 "用户名冲突：<username>"；更新时 email 冲突同样跳过该字段的更新并记录；归档部门失败（下面还有手工部门）、设置上级成环等单项错误同样只记录、不中止。
- **保护**：外部目录既没有部门也没有人员时视为配置或权限错误，本次同步失败且不写入（防止误停用全部人员）。
- 每次同步的差异报告（`platform.SyncReport`）写入任务的 `result`。
- **离职（ADR-076）：** 本次被停用的人员记入报告 `departed: [{userId, username, managerId?, handoverId?}]`，停用时写 `users.left_at`（重新在职时清空）。`sync.handoverTo = manager` 且其直属上级在职时，自动创建离职交接（范围：负责人、待办、分享；发起人为 `system`，第 9.7 节）；否则给全部在职的平台管理员发站内通知 "人员离职待交接：<用户名>"。此人已有进行中的交接时跳过；处理失败只记入报告 `errors`，不使同步失败。

### 9.4.3 调度与手工触发

- 手工触发：`platform.idp.sync` 入队 `idp.sync` 任务（`unique_key = idp.sync:<IdP ID>`）。
- 定时：平台内置定时任务 `org_sync`（第 11.6 节）每分钟执行一次调度检查：对每个启用且 `sync.enabled = true` 的 IdP，按其 `sync.schedule`（缺省 `0 2 * * *`，按 `server.timezone` 解释）计算 `(上次触发, 当前]` 内最晚的计划时间，有则入队 `idp.sync` 任务（`unique_key` 同上，已有排队或执行中的同步时不重复入队）。上次触发时间存在 `platform.schedule_state`，键为 `idp:<IdP ID>:<hex(sha256(<cron> " " <时区>)) 前 8 位>`；新键（新启用或修改了 schedule）写入当前时间、本次不触发；停机期间错过的只补最近一次（与第 11.6 节相同）。

## 9.5 服务账号

- 每个 `kind = service` 的客户端对应一个 `is_service = true` 的用户；`platform.oauth.client.revoke` 吊销 `service` 客户端时，在同一事务中把该服务用户置为 `disabled` 并按第 9.2 节吊销其会话与令牌，结果与审计的 `result_summary` 中以 `serviceUserDisabled` 注明；该用户不能登录界面，没有浏览器会话，不能完成人工确认和重新认证（调用需要确认的能力返回 `confirmation_unavailable`）。
- `/auth/login`、`/auth/reauth` 拒绝所有 `is_service = true` 的用户（与密码错误相同的响应）；令牌端点只为 `kind = service` 客户端绑定的服务用户签发 `client_credentials` 令牌；`platform.user.reset_password` 对 `is_service = true` 的用户返回 `invalid_input`。
- 服务账号的权限 = 它在各应用中被绑定的角色（与普通用户相同）。
- `client_credentials` 签发的 token 的 `sub` 为服务用户 ID；审计中 `client_id` 与 `user_id` 都会记录。
- 内置的 `system` 用户（第 8.3 节）不对应任何 OAuth 客户端，不能取得令牌。

## 9.6 岗位、职级与汇报线（ADR-070）

- **岗位**（`platform.position`）：编码唯一（审批 DSL 按编码引用），名称，职级 `level`（整数，越大越高），状态 `active | archived`。能力 `platform.position.list / create / update / archive`；`list` 默认不含已归档岗位（`includeArchived: true` 时包含），每项带任职人数 `holderCount`。归档后不能再任命，已任职人员不变。
- **人员岗位**（`platform.user_position`）：一人可多岗，可指定任职部门；最多一个主岗位。`platform.user.set_positions {userId, positions: [{positionId, departmentId?, isPrimary?}]}` 整体替换，未标主岗位时第一个为主岗位；岗位不存在或已归档、部门不存在或已归档、多个主岗位 → `validation_failed`。输出 `{userId, level, positions}`。
- **职级**：`users.level` = 主岗位的职级，没有岗位时为 0。由 `set_positions` 与 `position.update`（修改职级时同步以其为主岗位的人员）在同一事务内维护，不使用触发器。CEL 中为 `user.level`（第 5.15.1 节），Subject 构建时以 `zeokeel_platform_rw` 读取。
- **用户输出**：`platform.user.get` / `list` / `me` 的用户带 `level`、`leftAt` 与 `positions: [{positionId, code, name, level, departmentId, isPrimary}]`（主岗位在前）。
- **汇报线**：仍为 `users.manager_id`（`platform.user.update`）；部门负责人 `department.leader_id`；**分管领导** `department.supervisor_id`（`platform.department.update` 的 `supervisorId`，`null` 清空；`org.tree` 输出带 `supervisorId`）。
- **停用即离职**：`platform.user.disable` 写 `left_at`（已有值时保留），输出带 `handoverSuggested: true` 提示发起交接（9.7）；`platform.user.enable` 清空 `left_at`。

## 9.7 离职交接（ADR-076）

把一个人在各应用中负责的记录、待办审批与收到的记录分享转给接收人，避免离职后审批卡住、数据无人负责。平台管理员在控制台发起（停用用户后界面提示），组织同步检测到离职时可自动发起（第 9.4.2 节）。

- **能力**（第 10.13 节）：`platform.handover.preview {userId, apps?}` 列出各应用的记录数、待办数、分享数与 "写死此人的规则"，不做修改；`platform.user.handover {userId, toUserId, scope?: {owner = true, tasks = true, shares = true, roleBindings = false}, apps?}` 写入 `platform.handover`（`status = queued`）并入队任务 `platform.handover`（队列 `maintenance`），返回 `{id, jobId}`；`platform.handover.get {id}` / `list {userId?, limit?}` 读取进度与报告。接收人必须在职，不能是本人；同一人已有排队或执行中的交接时 409 `conflict`（`details.handoverId`）。
- **执行**：任务逐应用（`apps` 省略时为全部 `active` 应用，按 key 排序）经注入接口 `platform.RecordHandover`（第 3.3 节，`cmd/zeokeel` 以 data、workflow 实现）处理：
  1. 负责人：以系统身份把 `owner_id = 交出人` 的未删除记录改为接收人，**每批 500 条一个事务**（每次只处理一个对象），不检查权限与审批锁，逐条写历史（action `assign`）与 `record.updated` 事件，每批一条应用审计（`<app>.<object>.handover`）；外部对象不参与。
  2. 待办审批：交出人 `status = pending`、`kind = approve` 的任务以交出人身份逐个转交（`<app>.approval.transfer` 同一路径，审批意见 "离职交接"）；接收人是发起人等不能转交的列入报告 `skippedTasks`。
  3. 分享：`subject_type = user` 指向交出人的分享改为接收人；接收人已有同一记录的分享时取较高级别（edit > read）与较晚的到期时间。
  4. `roleBindings = true` 时把交出人的直接角色绑定（含按部门授予）复制给接收人（`NOTIFY roles_changed`）；交出人的绑定保留。
  5. 报告列出当前发布版本中按用户 ID 写死此人的审批人、并行分支与抄送，以及此人直接拥有的角色（`staticRefs`），供管理员修正 DSL 或角色。
- **进度与报告**：`platform.handover.report = {apps: [{app, title, status: queued|running|succeeded|failed, records: {moved, total}, tasks, shares, roleBindings, skippedTasks?, staticRefs, error?}]}`，每批后更新；每个应用结束写一条平台审计（`platform.user.handover`，`args.source = handover_job`，操作人为发起人）。任一应用失败时交接置为 `failed` 并返回错误，任务按队列规则重试；重试时已成功的应用跳过，其余重新执行（各步骤幂等）。全部成功为 `succeeded`。

## 9.8 审批委托（ADR-075）

用户为休假、出差等期间设置受托人，期间内新生成的待办审批交给受托人（审批引擎经 `workflow.Directory.ActiveDelegate` 读取，第 11.5 节）。数据在 `platform.approval_delegate`。

- `platform.delegate.set {userId?, delegateId, startsAt, endsAt, apps?, reason?}` → `{id, warning?}`：省略 `userId` 为本人，为他人设置需 `platform_admin`；`endsAt` 必须晚于 `startsAt` 与当前时间；受托人必须在职且不是本人；同一委托人的委托期间不能重叠（409）；`apps` 省略为全部应用。受托人在同期也设置了委托时仍允许，`warning` 提示 "委托不传递"。
- `platform.delegate.list {userId?, asDelegate?}`：本人的委托（`asDelegate = true` 时为委托给本人的），新的在前，含已结束的；查看他人需 `platform_admin`。
- `platform.delegate.revoke {id}`：委托人、设置人或 `platform_admin`；尚未开始的删除，进行中的把 `ends_at` 设为当前时间（已交给受托人的待办不收回）。
- `platform.delegate.apply {id}` → `{moved, skipped}`：委托生效期间，把委托人已有的待办审批（委托范围内的应用）转交给受托人（审批意见 "审批委托"，同 9.7 第 2 步）；不在生效期间时 409。

## 9.9 开放 API 访问令牌（ADR-080）

外部系统（脚本、ERP、集成平台）以 `Authorization: Bearer <令牌>` 调用 `/api/call/*`、`/api/capabilities`、`/api/openapi.json`（第 10.11 节），通道为 `ChannelAPI`（10.1.1）。三种令牌：

| 令牌 | 形式 | 身份 | 签发 |
|---|---|---|---|
| 个人访问令牌 | `zkp_<ID>_<密文>` | 本人；`ClientID = pat:<令牌 ID>` | 本人在 "个人设置 → API 令牌" 创建（`platform.token.create`，仅界面） |
| 服务账号密钥 | `zks_<ID>_<密文>` | 服务客户端绑定的服务用户（9.5）；`ClientID` 为该客户端 | 平台管理员在 "OAuth 客户端 → API 密钥" 创建（`platform.token.service.create`，仅界面，`high`） |
| OAuth 访问令牌 | JWT | 同第 9.3 节 | `client_credentials`（服务账号）或授权码流程，`resource = <public_url>/api` |

- **格式与存储：** `<ID>` 为令牌 UUID 的 Base32（无填充，26 字符），`<密文>` 为 32 字节随机数的 base64url（43 字符）。`platform.api_token`（4.5.4）只存 `sha256(完整令牌)`，比较用常量时间；`display_prefix` 为前 12 个字符，用于辨认。明文只在创建结果中出现一次（`SecretOutput`，10.1.1）。
- **scope：** 创建时选择（第 8.2 节的 `platform:*`、`app:<key>:*`），最多 20 个；个人令牌不得超出本人当前权限（8.11）。调用时最终权限 = scope ∩ 用户当时的角色（与 OAuth 令牌相同）；`/api/capabilities` 与 `/api/openapi.json` 对 `ChannelAPI` 只列出 scope 覆盖的能力。
- **有效期：** 必填，个人令牌不超过设置 `api_token.max_days`（默认 365 天），服务账号密钥不超过 `api_token.service_max_days`（默认 730 天）；系统任务 `api_token_expiry_notice`（每天 09:00）为 7 天后到期的令牌给持有人（服务密钥为创建人）发站内通知。
- **校验：** 按 ID 读取令牌行（缓存 60 秒），检查哈希、未吊销、未过期、用户 `active`、服务客户端未吊销，以及设置 `api_token.enabled`（默认 `true`；为 `false` 时全部长期令牌不可用）。最近使用时间与来源 IP 异步写回，每个令牌最多 5 分钟一次。
- **吊销：** `platform.token.revoke`（本人或 `platform_admin`，幂等）写 `revoked_at`，并发出 `auth_revoked {client: "pat:<ID>"}`（4.3），各实例删除缓存，最长 60 秒内处处失效。停用用户、吊销服务客户端时其令牌随之失效（用户 / 客户端状态检查）。
- **MCP 端点：** 设置 `api_token.allow_mcp`（默认 `true`）时长期令牌也可用于 `/mcp/*`（不检查受众，scope 照常）；为 `false` 时 MCP 只接受 OAuth 访问令牌。
- **确认：** `ChannelAPI` 与 MCP 同为外部通道，按第 10.6.2 节条件 1–4 需要确认：个人令牌得到 428 与确认链接，由本人在平台确认；服务账号没有浏览器会话，得到 `confirmation_unavailable`。
- **审计：** 令牌的创建与吊销记审计（不含令牌）；以令牌发起的调用在审计与调用日志中 `channel = api`、`client_id` 如上表。

## 9.10 组织内多公司与分级管理员（M5，ADR-095、ADR-096）

- **公司**：部门可以标记为公司（`platform.company.set {departmentId, isCompany, info?}`，`platform_admin`），公司信息 `info` 为 `{legalName?, shortName?, taxId?, address?}`。公司可以嵌套（集团 ⊃ 子公司 ⊃ 孙公司）。部门的所属公司是它自己或最近的公司祖先；用户的公司集合为各部门所属公司的并集，主公司为主部门所属的公司。这不是多租户：人员、组织、应用、审批都在同一个部署中共用。
- **用途**：对象声明 `spec.company`（第 5.5.9 节）后记录带所属公司，角色可用 `rows: [{scope: company}]` 只看本公司（默认含下属公司）的数据（第 8.5 节）；CEL `user.company` / `user.companies`（第 5.15.1 节）；应用可归属某公司（`platform.app.company_id`，新建时取创建者的主公司，`platform.app.set_company` 修改）。
- **分级管理员**（平台角色 `org_admin`）：由 `platform_admin` 或上级分级管理员绑定，绑定时选择管理范围（部门，含下级）。分级管理员在控制台 "平台管理" 中只看到人员、部门、用户组、平台角色（只有分级管理员）、审计，内容按范围裁剪（`platform.user.me` 的 `adminScope`）；范围规则见第 8.3 节。分级管理员不能修改自己与同级管理员、不能修改范围根部门、不能管理绑定了平台角色的用户组、不能授予其他平台角色，因此不能自我提权。
- **控制台**：平台管理 "公司" 页（`platform_admin`）列出部门树，可标记公司并填写公司信息；"平台角色" 页授予分级管理员时选择管理范围；用户组表单可选归属部门。
