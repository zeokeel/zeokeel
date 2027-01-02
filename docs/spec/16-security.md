# 16 安全

## 16.1 威胁模型

| 威胁 | 来源 | 主要防御 | 章节 |
|---|---|---|---|
| 越权读取数据 | 普通用户、被授权的 Agent | 查询编译器注入行级谓词 + 字段投影；RLS 兜底；过滤、排序、聚合、跨对象引用的字段必须满足读规则 | 7、8.8、8.10 |
| 越权写入 | 同上 | 写入管道按授予该动作的条目逐条判定行范围与 `when`；先判权限后判 `row_version`，不可读记录返回 404 | 7.5、8.8 |
| 通过全文检索推断不可读字段 | 普通用户 | `search_doc` 按字段分行，只匹配当前用户可读字段与可见附件 | 13.2 |
| 关联他人附件以获得读取权限 | 普通用户 | 写 `file_link` 前校验文件状态、上传者或可读性、目标字段 | 13.1.3 |
| Agent 被提示注入后执行危险操作 | 数据或外部内容中的恶意指令 | 服务端确认闸门（确认页只由用户本人在浏览器完成）；MCP 接入阶段；客户端策略；风险分级 | 10.6、10.9.3 |
| AI 助手被提示注入后冒充用户 | 数据或 DSL 中的恶意指令 | 助手以 `ChannelAssistant`、`ClientID = web-console:assistant` 调用（不是 UI 通道）：确认、同意类能力只在界面暴露，对它在 registry 第 ① 步视为不存在（`not_found`）；只能调用 `Expose.MCP = true` 且在助手工具集内的能力；审计可区分助手与用户本人 | 10.1.1、10.6.1、14.1 |
| 跨应用越权（流程） | 某应用的管理员编写的流程 | 以 `system` 运行的流程只能调用本应用能力与 `platform.notification.send`；`system` 的隐式 `rol_admin` 只在 `Principal.App` 内有效 | 10.5、11.4.2 |
| 确认被程序自动通过 | 恶意或有缺陷的 MCP 客户端 | form 模式的数据经过客户端，服务端无法证明回答来自用户本人，因此不接受 form elicitation 作为确认；`platform.confirmation.view` / `decide` 只在界面暴露；确认页要求浏览器会话 + 同一用户（`critical` 能力另要求重新认证）；MCP Apps iframe 中的提交不算确认；确认状态原子转换防止重复执行 | 10.6、10.12、12.8 |
| 令牌被盗用于其他服务 | 令牌泄露 | `aud` 精确绑定到端点；10 分钟有效期；刷新令牌轮换与重用检测 | 9.3 |
| 用户停用或撤销授权后令牌仍可用 | 离职用户、被撤销的客户端 | access token 有效期 10 分钟；RS 每次请求校验用户状态与客户端状态（缓存 ≤ 60 秒）；撤销时吊销刷新令牌，已签发的 access token 最多 10 分钟内自然失效（不维护吊销列表） | 9.3.4 |
| CSRF | 恶意网站 | `SameSite=Lax` + 非 GET 请求校验 `Origin` | 9.2 |
| 附件 XSS | 上传恶意 HTML/SVG | 下载一律 `Content-Disposition: attachment`；`CSP: sandbox`；`nosniff`；服务端检测 MIME；预览只允许图片（不含 SVG）和 PDF；可选（推荐）独立文件域名 | 13.1.5 |
| SQL 注入 | 输入 | 业务 SQL 只由编译器生成，标识符来自快照（白名单），值全部参数化；DSL 中的名字经正则校验 | 6、7 |
| DSL 注入（恶意 DSL） | 应用管理员、AI 助手 | DSL 不能包含 SQL；CEL 有成本上限；脚本运行在 goja 沙箱中，没有文件、网络、进程访问 | 5 |
| 沙箱内程序外发数据（exfil） | 被提示注入的 Agent 生成的代码 | **接受开放出网**（不加白名单），改为强制经平台代理并按主机聚合记录收发字节数，事后可查；任务详情与 `/admin/runtime` 可追溯（第 20.2.6 节） | 16.7、20.2.6 |
| 容器逃逸（用户隔离运行时启用时） | 用户在沙箱内执行的任意程序 | `CLONE_NEWUSER` 把容器 root 映射为宿主非特权 uid；`pivot_root` 后卸载旧根并清理 fd；`NO_NEW_PRIVS` + 清空 capability 后才 `setuid`；`/sys/fs/cgroup`、`/proc/sys` 只读重挂；业务数据只能经 `zeokeel-call` 回能力管道 | 16.7、20.2 |
| 浏览器插件越权操作（启用时） | 被页面内容诱导的 Agent | 域级授权（每个 origin 单独确认）；非幂等请求与带凭据跨域请求逐次确认；站点黑名单；动作全量进 `platform.audit` 哈希链 | 16.8、20.6.5 |
| 脚本拒绝服务 | 恶意或有缺陷的脚本 | 超时、调用栈深度、源码与输入输出大小限制（超时默认 1000 ms、上限 10000 ms，`vm.Interrupt`；调用栈 256；源码 ≤ 64 KB；输入输出各 ≤ 1 MB；`ctx.call` ≤ 100 次；`ctx.log` ≤ 100 行）；每实例并发脚本数 ≤ `max(4, 2 × CPU)`。不限制内存（goja 没有内存上限 API），依靠超时与输入输出大小限制 | 5.9.2、11.8 |
| 出站请求失控 | Webhook、Connector、CIMD 拉取、`call: http`、AI 助手的模型地址 | 统一的出站客户端：只允许 http / https，重定向次数、超时与响应大小上限，不携带平台凭据，记录目标主机与实际连接的 IP。**不限制内网地址**（企业部署的目标大多在内网，ADR-027）：能配置出站目标的人（应用管理员、平台管理员、部署者）本身受信，目标可由审计与出站日志追溯 | 16.6 |
| 凭据泄露（数据库） | 运行时进程被攻破 | 三个登录角色分离；运行时没有 DDL、CREATEROLE、BYPASSRLS；事务内 `SET LOCAL ROLE` 到应用的 `zeokeel_app_<key>_rw` 角色；运行时不持有 `zeokeel_admin` 凭据 | 4.2 |
| 静态数据泄露 | 数据库备份被盗 | 密钥、第三方凭据、TOTP 种子用 DEK 加密；KEK 不在数据库中。敏感业务字段 P0 不加密（16.3），依靠企业的数据库与备份加密 | 4.4、16.3 |
| 审计被篡改 | 运行时进程 | 运行时角色对审计表只有 INSERT/SELECT；P2 提供哈希链 | 10.8 |
| 长期 API 令牌泄露 | 脚本、代码仓库、外部系统 | 只存 SHA-256；必填有效期（个人 ≤ 365 天）；scope 不超出本人权限；高风险操作仍需本人确认、服务账号不能确认；最近使用时间与 IP 可查；吊销 60 秒内生效；可整体停用（`api_token.enabled`） | 9.9 |
| 伪造的入站请求 | 外部（知道入站地址的人） | 入站接口必须鉴权（HMAC 签名或共享令牌，常量时间比较；时间戳签名 ±300 秒防重放），可选 IP 白名单；按接口限频与请求体大小上限；以 `runAs` 身份只能调用本应用、通过 MCP 暴露、query 或幂等的能力；`dedupe` 去重；日志不保存请求体与密钥 | 5.20、11.10 |
| 匿名入口被滥用（刷单、垃圾提交、上传占用存储） | 外部（公开表单） | 只能写白名单字段，`defaults` 覆盖提交值，以 `runAs` 身份经完整写入管道；签名 `formToken`（2 小时）、蜜罐、最短填写时间、浏览器工作量证明、每 IP 每小时与每天总数限额、可选邮箱验证码；上传引用绑定表单与字段，未关联文件 24 小时后成为孤儿并清理；进度链接为签名令牌，只返回声明的进度字段。不做图形验证码；不做跨实例的精确限流（ADR-086） | 11.11、13.1.3 |
| 暴力破解 | 外部 | 登录失败锁定（按用户名）；限流；MFA | 9.2.1 |
| 凭据泄露（代码仓库） | 开发者、CI 配置、提交历史 | 公开仓库启用 GitHub Secret scanning 与 push protection；凭据只由部署流程生成、不写入代码和日志；`.env` 不入库 | 16.9、ADR-559 |
| 供应链 | 依赖引入与更新 | 锁文件；`govulncheck`、`pnpm audit`；许可证检查；可复现构建；Dependabot alerts / security updates；PR 的 Dependency Review（高危漏洞与许可证）；CodeQL 代码扫描（Go / JS/TS / Actions 工作流） | 2.5、16.9、17、ADR-559 |

## 16.2 安全响应头（主站）

```
Strict-Transport-Security: max-age=31536000; includeSubDomains
Content-Security-Policy: default-src 'self'; script-src 'self' 'unsafe-eval'; style-src 'self' 'unsafe-inline';
  img-src 'self' data:; connect-src 'self' [<files.public_url>]; frame-ancestors 'none';
  worker-src 'self' blob:; base-uri 'none'; form-action 'self' [<files.public_url>]
X-Content-Type-Options: nosniff
Referrer-Policy: strict-origin-when-cross-origin
Permissions-Policy: camera=(), microphone=(), geolocation=()
Cross-Origin-Opener-Policy: same-origin-allow-popups
```

- `style-src 'self' 'unsafe-inline'`：antd 6 默认的 CSS-in-JS 在运行时插入 `<style>`（第 2.3.2 节）。不使用 nonce。
- `script-src 'self' 'unsafe-eval'`：脚本不允许内联，也不允许外部来源；允许 `'unsafe-eval'` 是因为表单校验与规则求值依赖 ajv（JSON Forms 内置）在运行时生成校验函数（ADR-017）。
- `[<files.public_url>]` 只在配置了独立文件域名时出现（第 13.1.5 节）；未配置时附件走同源 `/files/*`，由 `'self'` 覆盖。
- `connect-src` 包含文件域名：浏览器向 `files.public_url` 直接 `PUT` / `POST` 上传（第 13.1.3 节）；文件域名的 CORS 只允许来源 `server.public_url`、方法 `PUT, POST`、请求头 `Authorization, Content-Type`，不允许凭据（第 13.1.5 节）。
- `form-action` 包含文件域名：下载通过向文件域名提交 POST 表单完成（第 13.1.4 节）。
- `img-src` 不包含文件域名：下载需要令牌，不能直接用 `<img src>` 引用。附件预览（P1）方案确定时同步调整 `img-src`（第 13.1.5 节）。
- `Permissions-Policy` 按请求路径取值（ADR-098）：站点页面——移动端 `/m`、`/m/*`，应用站点 `/a/<key>…`，测试版站点 `/t/<key>…`，公开表单 `/p/<…>`——为 `camera=(self), microphone=(), geolocation=(self)`，供扫码、拍照与定位控件（第 12.6 节）使用；控制台其他页面、`/api/*` 与静态资源保持上面的全部禁用。麦克风始终禁用。
- `Cross-Origin-Opener-Policy: same-origin-allow-popups`（ADR-484）：本站页面打开的授权弹窗（个人 MCP 连接的登录授权等）跳到对方站点后仍保留 opener 关系；`same-origin` 会在弹窗跳走时切断关系，原页面把弹窗当作已关闭，回调页也无法通知原页面。其他站点打开本站页面时仍与之隔离。
- `worker-src blob:`：Monaco Editor 的 worker。
- 可安装应用（第 12.14 节）：manifest 没有单独的 `manifest-src`，由 `default-src 'self'` 覆盖；Service Worker（`/sw.js`、`/m/sw.js`，同源）由 `worker-src 'self'` 覆盖；入口页仍无内联脚本。CSP 因此不变。

## 16.3 敏感数据

| 数据 | 存储 | 显示 |
|---|---|---|
| 用户密码 | argon2id（m=64 MiB, t=3, p=2） | 永不显示 |
| TOTP 密钥、IdP 客户端密钥、Connector 凭据、Webhook 签名密钥、S3 密钥（存库时）、AI 模型 API key（`platform.setting`） | AES-256-GCM（DEK），密文格式见第 4.4 节 | 永不回显；修改时只能整体替换 |
| OAuth 客户端密钥、刷新令牌、会话 ID | SHA-256 | 只在创建时显示一次 |
| 待确认调用中的密钥参数（能力声明的 `SecretInput`：密码、IdP 密钥、应用密钥值、外部服务 API key 等） | `pending_confirmation.args` 中以 `dek_platform_secrets` 加密（`zeokeel-sealed:` 前缀），确认执行时解密；审计中为 `"***"`（第 10.1.1 节） | 确认页显示为 `"***"` |
| 上传下载令牌、MRTR `requestState`、查询游标 | 不存储；HMAC-SHA256 签名（平台签名密钥，第 4.4 节） | — |
| BI 登录角色 `zeokeel_bi_<key>` 的密码 | PG 中以 SCRAM 存储；平台不保存 | 由 `<app>.bi.credentials.reset` 生成，只显示一次（第 6.18 节）；能力声明 `SecretOutput`，幂等记录、确认结果、审计都不保存明文，重放返回 `"***"`（第 10.1.1、10.7 节） |
| `x-zeokeel-sensitive: true` 的业务字段（P0） | **按原类型存储，不加密** | 有读权限时正常显示；查询或读取包含该字段时写字段级审计（第 10.8 节）；BI 视图默认排除（第 6.18 节）；变更历史中保存为 `"***"`（`history.mask_sensitive`，第 7.9 节）；审计参数与日志中脱敏；可以过滤和排序（仍受字段读规则约束） |

- 敏感字段的字段级加密（列存密文、等值过滤用盲索引）为 P2，由字段键 `x-zeokeel-encrypted: true` 开启，规则见第 5.5.10 节；P0 依靠数据库访问控制、RLS、审计与企业的存储加密。部署文档必须写明这一点。

## 16.4 安全开发要求

- 每个能力的 handler 必须有授权测试：无权用户调用返回 forbidden；行级范围外的记录返回 not_found（不泄露存在性）。
- 查询编译器和 CEL→SQL 翻译器有模糊测试（`go test -fuzz`），断言生成的 SQL 只引用快照中的标识符。
- 慢速客户端不能占住服务端资源（ADR-474）：每个 `http.Server` 必须设 `ReadHeaderTimeout` 与 `IdleTimeout`，请求体读取与流式写出按第 15.9 节设超时；SSE 写出慢的客户端在 30 秒内被断开，不会让持有锁或在等待写出的生产方（搭建助手回合、Agent 事件流）永久挂住。`tools/archcheck` 的源码守卫检查 `http.Server` 字面量（第 17.6.2 节）。
- 发布前由非作者完成安全评审清单（`docs/security-checklist.md`）。
- 每个大版本发布前应当进行一次第三方渗透测试（P1 起）。

## 16.5 漏洞披露

- 仓库包含 `SECURITY.md`：报告邮箱、响应时间（3 个工作日内确认，90 天内披露）。
- 安全修复同时发布到当前大版本和上一个大版本。

## 16.6 出站请求

平台代表用户或应用向外发起的所有 HTTP 请求，都必须经过同一个出站客户端（第 5 层设施包 `internal/outbound`，第 3.2 节；业务代码**禁止**直接使用 `http.DefaultClient` 或自建 `http.Client`；`tools/archcheck` 的源码守卫禁止 `http.DefaultClient` 与 `http.Get` / `Post` / `PostForm` / `Head`，自建 `http.Client` 必须设 `Timeout`，白名单为 `internal/outbound/`、`web_fetch`（`agent_web_fetch.go`）、MCP 客户端（`federation/mcpclient.go`）与 OIDC（Transport 委托 `outbound.Client`），第 17.6.2 节，ADR-474）。适用于：Webhook 投递（第 11.7 节）、HTTP 连接器（第 5.14 节）、流程 `call: http`（第 5.7 节）、CIMD 元数据拉取（第 9.3.3 节）、上游 OIDC 发现与 JWKS、AI 助手的模型地址（第 14.2 节）、外部 MCP 服务与 OpenAPI 接口及其 OAuth 令牌端点（第 10.14 节）。

| 规则 | 规定 |
|---|---|
| 协议 | 只允许 `http://` 与 `https://`（其他协议如 `ftp://`、`file://` 拒绝）；面向公网的目标建议使用 `https://` |
| 目标地址 | **不限制**：私有网段、回环、链路本地地址与内网域名都允许（企业部署的模型服务、Webhook 接收端、内部系统 HTTP / MCP 接口大多在内网，ADR-027）。客户端自行解析主机名后按顺序连接解析出的地址，以便记录实际连接的 IP |
| 白名单（已废弃） | 原配置项 `security.outbound_allowlist` 已废弃且不再生效（ADR-027）：配置文件中保留不报错、不校验取值，启动时记录一条 "已废弃" 警告日志 |
| 重定向 | 最多 3 次；每一跳同样经过协议检查 |
| 超时 | 默认 10 秒（连接、TLS 握手、读取响应的总时间）；Connector 可用 `timeoutMs` 声明，上限 30 秒（第 5.14 节）。**流式响应**（调用方声明 `Stream`，目前只有 AI 助手的模型调用，第 14.2 节）的总超时上限为配置 `security.outbound_max_stream_timeout`（默认 30 秒即不放宽，上限 30 分钟），未指定时取该值。调用方可另设**空闲超时**（`IdleTimeout`：收到响应头后两次读取之间的最长间隔，超过时中止并报 "读取响应空闲超时"）；助手的模型调用为 60 秒 |
| 响应大小 | 上限 1 MB；文件下载类（P1 起从 URL 导入附件）上限 100 MB；超过时中止读取并报错。**流式响应**（调用方声明 `Stream`）按行限制而不是按累计字节：**单事件（单行）上限 1 MB，总量上限 64 MB**（`outbound.MaxStreamLineBytes`、`outbound.MaxStreamTotalBytes`；单次请求可用 `RequestOptions.MaxStreamTotalBytes` 调整，不超过 100 MB）；声明了 `Content-Length` 的流式响应按总量上限判断。超限时返回 `*outbound.ResponseTooLargeError`（`errors.Is(err, outbound.ErrResponseTooLarge)`，区分单行 / 总量与生效上限）（ADR-031） |
| 代理 | 不使用环境变量中的 HTTP 代理（`HTTP_PROXY` 等）；需要代理时 P1 增加配置项 |
| 请求内容 | 不自动携带任何平台凭据；User-Agent 为 `zeokeel/<版本>` |
| 路径限制 | 调用方声明了路径白名单时（如 Connector 的 `allowedPaths`，第 5.14 节），先对请求路径做规范化再匹配：百分号解码一次（解码后仍含 `%` 编码的 `/`、`\`、`.` 时拒绝）、合并重复的 `/`、去掉 `.` 段并解析 `..` 段（越过根时拒绝）；`*` 只匹配一个路径段。实际发出的请求使用规范化后的路径，禁止 "匹配用规范化路径、发送用原始路径" |
| 记录 | 每次出站请求记录目标主机、解析出的 IP、状态码、耗时、字节数（不记录 body）；被拒绝的请求记录拒绝原因 |

- 违反规则的请求返回明确错误（如 "不支持的协议 ftp，只允许 http 和 https"）；在 DSL 校验阶段能静态判断的（Connector 的 `baseUrl` 不是 `http://` / `https://`）直接校验失败。
- **例外：** 附件的 S3 后端（第 13.1.1 节）使用 aws-sdk-go-v2 自带的 HTTP 客户端，不经过 `internal/outbound`：目标地址只来自部署者的配置文件（`files.s3.endpoint`），不受用户或 DSL 控制，且需要 S3 SDK 的签名与分片上传。同类例外只允许 "目标完全由配置文件决定" 的连接（SMTP 也属此类），新增时必须修改本条。LDAP / AD（登录与组织同步，第 9.1.1、9.4.1 节）不是 HTTP，同样不经 `internal/outbound`：目标来自平台管理员配置的 IdP，属于内网目录连接，适用 ADR-027（不限制内网地址），连接只允许 `ldaps://` 或 StartTLS（显式 `allowInsecure` 除外）。

## 16.7 用户隔离运行时（沙箱）的隔离边界

**仅当部署启用 `runtime.enabled` 时适用**（第 1.2.1 节、ADR-148）。关闭时本节不生效，助理退回「只对话 + 调能力」模式。

| 项 | 规定 |
|---|---|
| 必需前提 | 容器以 root 启动，且 `runtime.enabled`、`zeokeel runtime doctor` 通过；不满足则**自动禁用并显式提示**，不静默降级 |
| 命名空间 | **必须** `CLONE_NEWUSER`；同时 `NEWNS`/`NEWPID`/`NEWUTS`/`NEWIPC`/`NEWNET`。不用 userns 时容器 root + `SYS_ADMIN` 等于没有隔离，**禁止**以此配置上线 |
| uid 映射 | 容器 root 映射到配置区间（`runtime.uid_range`）内的宿主非特权 uid，同一宿主不重复分配；记录在 `platform.user_runtime.host_uid` |
| 权限时序 | unshare 与 mount 必须在**非特权 uid 或 userns 内**完成；`pivot_root` 成功后 `umount2("/", MNT_DETACH)` 卸载旧根、`chdir("/")`、清空除 0/1/2 外的全部 fd、`PR_SET_NO_NEW_PRIVS`、`capset` 丢弃全部 capability |
| 只读挂载 | `/sys/fs/cgroup`、`/proc/sys` 以 `ro,nosuid,nodev,noexec` 重挂；不放行 `release_agent`、`bpf`、`init_module` |
| 网络 | `CLONE_NEWNET` + **每沙箱一对 veth**（沙箱侧 `/30` 地址，宿主侧是唯一网关），**出网完全开放**（不设域名白名单、不限制内网与端口），但**一律强制经平台代理**：宿主 nftables 按 veth 接口名把出站 TCP 全部重定向到代理端口，程序即使不读 `HTTP_PROXY` 也无法绕过（第 20.2.6 节） |
| 出网记录 | 代理按 `(task_id, host, port)` 聚合记录连接数、**发送字节数 `bytes_out` 与接收字节数 `bytes_in`**，60 秒 flush 一次，任务终态强制 flush，写入 `platform.sandbox_egress`，保留 180 天按月分区。不记录 URL 路径与 body；**不做 TLS 解密**（不向沙箱注入 CA） |
| 出网记录不可关闭 | 代理是强制项，记录无关闭开关。**禁止实现时擅自增加域名白名单**——这会让「能访问任何地址」的承诺失效（第 20.2.6 节） |
| 资源限额 | cgroup v2 限制 CPU、内存、磁盘、进程数；**超时与取消必须 kill 整个进程组**，只杀父进程会留孤儿 |
| 业务数据边界 | 沙箱内**禁止**直连数据库；一切业务读写经 `/usr/local/bin/zeokeel-call` 回平台，以任务卡身份 `Principal` 走完整能力管道，权限 = `allowedCaps`，不是用户全部权限 |
| 禁止项 | `--privileged`；宿主可写的敏感路径 bind；把 `/var/lib/zeokeel/users` 之外的宿主目录挂进沙箱 |
| 审计 | 每次 exec 写 `platform.audit`（`capability_id = platform.runtime.exec`），保留 365 天，沿用第 10.8 节哈希链 |

**测试要求**：容器逃逸负向用例必须纳入 CI——在沙箱内尝试二次 overlay、`ptrace` 兄弟进程、写 `/sys/fs/cgroup/release_agent`、访问 `/proc/1/root`，全部必须失败。

## 16.8 浏览器插件的越权边界与审计

**仅当部署启用浏览器插件时适用**（第 20.6.5 节）。插件以 `chrome.debugger` 执行任意 JS，能力等价于「以用户身份操作任意站点」，因此边界规定为「限制能去哪」，而非「是否要问」。

| 项 | 规定 |
|---|---|
| 授权粒度 | **域级**：首次对某个 origin 执行时单独确认一次，之后该 origin 在本次会话内免确认；断开连接即全部失效。**禁止**只做「会话级一次性授权」——那等于一次点击放开所有站点 |
| 必须逐次确认 | 非幂等的 HTTP 方法（POST / PUT / PATCH / DELETE）与携带凭据的跨域 `fetch`；会话内免确认只覆盖读（GET）与脚本求值 |
| 站点边界 | 银行、支付、政府类站点默认黑名单；`chrome://`、扩展页、DevTools 禁止；`file://` 默认禁止 |
| 执行限额 | 单次执行超时 30 秒；同一 tab 同时只允许一个动作 |
| 审计 | `{action, url, script 全文 + SHA-256, result, userId, taskId, at}` 写入 `platform.audit`，**保留 365 天**（与 10.8 节一致），纳入哈希链。**禁止**只写自有日志、只保留 90 天、或把脚本截断到固定字节数——恶意 payload 常在尾部，截断即丢失证据 |
| 用户可见 | `/me/browser` 常驻「助理正在操作浏览器」提示，一键断开全部连接；活动时间线实时可查 |
| 已知不可消除的风险 | 扩展读 `document.cookie` / `localStorage` 时，目标站点看到的请求与用户本人操作无异（同源、带 session cookie）。第 16.2 节的 `SameSite` 与 `Origin` 校验对扩展在页面内注入的 fetch 无效，因此只能靠上面的逐次确认与域级授权兜底，不能声称已消除 |

## 16.9 仓库与供应链安全（GitHub 原生，ADR-559）

仓库为 **public**，优先使用 GitHub 自带的安全能力，不引入 OSV-Scanner 等第三方扫描 workflow；依赖扫描继续保留 `govulncheck`、`pnpm audit`、许可证检查作为每次 push/PR 的门禁。

| 能力 | 配置 | 作用与边界 |
|---|---|---|
| Secret scanning + push protection | 仓库 Settings → Code security and analysis 开启（已通过 API 开启） | 扫描提交/PR 中的平台支持的密钥模式并在推送前拦截。当前仓库的 `secret_scanning_validity_checks` 由 GitHub 侧保持关闭（API 设置未生效，按 GitHub 可用性为准），不把它当作已启用能力 |
| Dependabot alerts + security updates | 仓库 Settings → Code security and analysis 开启（已通过 API 开启） | 依赖图漏洞告警，并在有可用修复时自动创建安全更新 PR；Go 依赖仍遵守第 2 章“不新增未登记依赖” |
| Dependabot 版本更新 | `.github/dependabot.yml` | 每周一 04:00（Asia/Shanghai）检查 `gomod /`、`npm /web`、`npm /test/e2e/playwright`、`github-actions /`；小版本/补丁按生态分组，大版本单独 PR；提交信息 `chore(deps):` / `chore(deps-dev):`。Docker 基础镜像不自动提 PR（需同步第 2 章版本表并通过 `versioncheck`） |
| Dependency Review | `.github/workflows/dependency-review.yml`，PR 到 `main` 触发 | PR 中新增/变更依赖：高危及以上漏洞阻止合并（与 `pnpm audit --audit-level high` 对齐），`runtime` 与 `development` scope 都检查；`allow-licenses` 与 `go-licenses --allowed_licenses` 同一白名单。公开仓库免费。 |
| CodeQL 代码扫描 | `.github/workflows/codeql.yml`，push/PR 到 `main`、每周定时、手动触发 | 使用 advanced setup（默认 setup 的 Go autobuild 无法先运行 CMake 生成品牌资源）：矩阵为 `go`（manual，`cmake -S . -B build -DZEOKEEL_GO_TEST_PLAN=OFF` 后 `CGO_ENABLED=0 go build -tags ne ./...`）、`javascript-typescript`（none）、`actions`（none，扫描工作流本身）；结果上传 Security → Code scanning。告警不默认阻断合并，按需在 ruleset 中启用代码扫描合并保护。 |

- 分支保护：`main` 的 required status checks 包含依赖审查与 CodeQL 各语言 job（见仓库 ruleset/branch protection）；分支保护与规则集也可能包含既有 CI。直接推送仍受 GitHub 权限控制。
- 以后如果仓库改为 private，Code scanning、Dependency Review、Secret scanning 等需要 GitHub Code Security / Secret Protection（GHAS）付费能力；`govulncheck`、`pnpm audit`、Dependabot alerts / security updates 不依赖该许可，届时需重新评估。
- 2027-01-02 评估过 `google/osv-scanner-action` 的 PR workflow：其主要覆盖与 `govulncheck`、`pnpm audit` 重叠，且为第三方可复用工作流；本仓库选择 GitHub 原生组合，暂不引入。若以后需要独立 OSV 数据库的 PR diff 视图或镜像 OS 包扫描，可作为补充单独评估，不改变本节的既有门禁。
