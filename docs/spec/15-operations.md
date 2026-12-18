# 15 运维：配置、命令行、安装、升级、备份、可观测性

## 15.1 配置

### 15.1.1 来源与优先级

从低到高：内置默认值 → 配置文件（`/etc/zeokeel/zeokeel.yaml` 或 `--config` 指定）→ 环境变量（`ZEOKEEL_` 前缀，`.` 换成 `__`，例如 `ZEOKEEL_DATABASE__URL`）→ 命令行参数。

`ZEOKEEL_` 前缀的环境变量全部是配置项。客户端命令 `zeokeel dsl apply` 的 API 令牌不是配置项，取自 `--token-file` 或环境变量 `ZK_TOKEN`（第 15.2 节，ADR-097）。

敏感项（数据库密码、KEK、S3 密钥）支持 `*_file` 形式，从文件读取（适配 Kubernetes Secret、Docker Secret）。

### 15.1.2 配置项

```yaml
server:
  listen: ":8080"
  public_url: "https://zeokeel.example.com"     # 必须；OAuth、MCP 资源标识、邮件链接都依赖它；主机必须是域名（WebAuthn RP ID 不能是 IP，本机用 localhost）
  roles: [api, worker]
  trusted_proxies: ["10.0.0.0/8"]               # 信任 X-Forwarded-For 的来源
  allowed_origins: []                            # MCP 浏览器客户端额外允许的 Origin
  shutdown_timeout: 30s
  timezone: "Asia/Shanghai"                      # 平台内置定时任务（第 11.6 节）的时间按此时区解释

database:
  url: "postgres://zeokeel_runtime@db:5432/zeokeel?sslmode=verify-full"
  runtime_password_file: /run/secrets/runtime_pw
  migrator_url: "postgres://zeokeel_migrator@db:5432/zeokeel?sslmode=verify-full"
  migrator_password_file: /run/secrets/migrator_pw
  pool:
    runtime_max: 0                               # 0 = max(8, 4 × CPU)
    worker_max: 8
    migrator_max: 4

security:
  kek_file: /run/secrets/kek                     # 32 字节 Base64；只有一个 KEK 版本时的简写（版本号 1）
  # kek_files:                                   # KEK 轮换期间同时列出新旧版本（第 4.4 节）；与 kek_file 二选一
  #   - {version: 1, file: /run/secrets/kek_v1}
  #   - {version: 2, file: /run/secrets/kek_v2}  # 新建 DEK 使用版本号最大的 KEK
  session_idle_timeout: 8h                       # 默认值；platform.setting 可覆盖（第 9.2 节）
  session_absolute_timeout: 168h                 # 默认值；platform.setting 可覆盖
  reauth_window: 5m
  # outbound_allowlist: []                       # 已废弃（ADR-027）：出站请求默认允许内网地址；旧配置中保留不报错，但不再生效（启动日志提示），第 16.6 节
  # outbound_max_stream_timeout: 10m             # 流式出站响应（AI 助手的模型调用）的总超时上限，≤ 30m；对应 outbound.Options.MaxStreamTimeout（第 16.6 节）。
                                                 # 未配置或 0：assistant.enabled 时 10m，否则 30s（ADR-030）；启动日志记录生效值

# 用户隔离运行时（ADR-148、ADR-170；默认关闭）。规范键为顶层 runtime.*；
# 兼容旧写法 security.runtime.*（两者同时出现时顶层非默认值优先；解析后统一归一化）。
runtime:
  enabled: false                                   # 开启后 platform.runtime.* 可用；关闭时返回 unavailable「未启用」
                                                   # 前置阻断（15.3.3）：当前 deploy/Dockerfile 为 distroless nonroot、无 ip/nft/rootfs；
                                                   # 未完成镜像/编排改造前，启用 runtime 时 egress.network 只能显式 off（环回代理回退，不得声称强制出网）
  uid_range: "100000-165535"                       # 映射到宿主的非特权 uid 区间；不含 0；默认 100000–165535（第 20.2.2 节）
  # 可选路径（默认 /var/lib/zeokeel/rootfs、/var/lib/zeokeel/users、/sys/fs/cgroup/zeokeel）：
  # rootfs_dir: /var/lib/zeokeel/rootfs             # 基础镜像解压目录（<sha256 64hex>/）；base_image 为空时自动发现唯一目录
  # users_dir: /var/lib/zeokeel/users
  # cgroup_root: /sys/fs/cgroup/zeokeel
  # base_image: "<64 位小写 hex>"                  # 可选；为空时自动发现 rootfs_dir 下唯一 64-hex 目录
  egress:
    mode: proxy                                    # 唯一取值：出网开放但经平台代理（第 20.2.6 节）
    network: auto                                  # auto（默认）：默认 Exec 接入 veth/nft 强制重定向（需 root+CAP_NET_ADMIN+宿主 ip/nft；不可用/失败自动回退环回+告警，doctor error/warn，不声称强制）；off：显式关闭重定向，仅 HTTP(S)_PROXY 注入
    flush_interval: 60s                            # 流量聚合落库间隔
    retention_days: 180                            # platform.sandbox_egress 保留天数（仅出网记录合规留存）
    # proxy_url: http://10.200.0.2:18080           # 可选全局代理：网络接入可用时被每会话 http://<网关>:<ProxyPort> 覆盖；回退/off 时用于注入 HTTP(S)_PROXY（仅 http/https、含主机、无凭据/查询串/片段/路径）；空=不注入
    # no_proxy: "127.0.0.1,localhost,::1"          # 可选：NO_PROXY/no_proxy；空=注入默认回环列表；禁控制字符/≤1024
    # subnet: 10.200.0.0/16                        # 会话网段（ADR-249）：IPv4，前缀 16–24，每会话一个 /30；同机多实例必须各用一段（如 10.201.0.0/16）
    # port_range: 20000-29999                      # 宿主代理端口池（ADR-249）：每会话占 2 个端口；同机多实例必须各用一段；zeokeel runtime doctor 的 egress-subnet 检查网段/端口占用
    # 说明：环境变量 ZEOKEEL_RUNTIME_EGRESS_PROXY_URL / ZEOKEEL_RUNTIME_EGRESS_NO_PROXY 可作 dev/部署兜底（仅当配置键为空时采用并校验）；
    # 宿主桥 socket 目录默认 <runtime.users_dir>/.bridge（≤100 字节；/run 只读环境不可用），ZEOKEEL_RUNTIME_BRIDGE_DIR 可覆盖（第 20.3.11 节）
  workspace_retention_days: 0                      # 用户级 workspace 保留天数；默认 0 = 永不自动删除（显式 >0 才允许 GC 清理，删除前写审计+站内通知）
  idle_timeout: 30m                                # 沙箱空闲回收时长（ADR-316）：没有任务在用且超过该时长未执行命令即停止，释放端口/网段/改动层；最小 1m
  disk:
    mode: auto                                     # 磁盘配额（ADR-269）：auto（默认；loop 设备与 mkfs.ext4/resize2fs/e2fsck 可用时用 image，否则 measure）| image（每用户稀疏 ext4 镜像，硬限制，沙箱内 df 显示配额）| measure（周期测量 + 执行前拒绝，软限制）；users_dir 跨宿主共享时必须用 measure
  files:
    zip_max_mb: 2048                             # 工作区打包下载上限（ADR-300）：签发下载地址时按选中文件合计检查；另限 5000 个文件
    scratch_retention_days: 7                    # 助理草稿区 .zeokeel/work/<对话>/ 在对话闲置多少天后删除（ADR-359）；0 = 不自动清理
    run_retention_days: 30                       # 归档区 .zeokeel/runs/<任务>/（命令完整输出、网页全文）最后写入多少天后删除（ADR-360）；0 = 不自动清理

worker:
  concurrency:                                   # 每个队列每实例的并发数（第 11.1.2 节）
    default: 8
    outbox: 8
    workflow: 8
    webhook: 4
    backfill: 1
    import: 2
    maintenance: 1

history:
  mask_sensitive: true                           # 敏感字段在变更历史中保存为 "***"（第 7.9 节）

files:
  backend: local                                 # local | s3
  public_url: ""                                 # 可选（推荐）：独立文件域名，如 "https://files.example.com"；为空时使用主站同源路径 /files/*（第 13.1.5 节）
  local:
    dir: /var/lib/zeokeel/files
  s3:
    endpoint: ""
    region: ""
    bucket: ""
    prefix: "zeokeel"
    access_key_id_file: ""
    secret_access_key_file: ""
    force_path_style: false
  max_size: 100MiB
  mime_allowlist:                                # 默认值；platform.setting 可覆盖（第 13.1.3 节）
    - image/png
    - image/jpeg
    - image/gif
    - image/webp
    - application/pdf
    - text/plain
    - text/csv
    - application/vnd.openxmlformats-officedocument.wordprocessingml.document
    - application/vnd.openxmlformats-officedocument.spreadsheetml.sheet
    - application/vnd.openxmlformats-officedocument.presentationml.presentation
    - application/zip

migration:
  small_table_rows: 100000
  small_table_bytes: 100MB
  backfill_batch: 500
  backfill_sleep: 50ms

mail:
  smtp_host: ""
  smtp_port: 587
  username: ""
  password_file: ""
  from: "ZeoKeel <noreply@example.com>"
  tls: starttls                                  # none | starttls | tls

observability:
  log_level: info                                # debug | info | warn | error
  log_format: json                               # json | text
  metrics_listen: ""                             # 为空时 /metrics 挂在主端口，仅允许 trusted_proxies 访问
  otlp_endpoint: ""                              # 为空时不导出追踪
  trace_sample_ratio: 0.05

assistant:
  enabled: false                                 # 只有开关在配置文件中；模型参数在 platform.setting（第 14.2 节）
search:
  embedding:                                     # 语义检索的嵌入接口（OpenAI 兼容，第 13.3 节）；base_url 为空时关闭
    base_url: ""                                 # 例如 https://llm.example.com/v1；经 internal/outbound（第 16.6 节）
    model: ""
    api_key_file: ""                             # 可选；以 Authorization: Bearer 发送
    dimensions: 0                                # 1–2000，须与向量表一致；更换维度须删除向量表后回填
```

- 启动时校验全部配置，任何错误都拒绝启动并输出全部问题。
- 运行时可调整的业务设置存在 `platform.setting` 中，通过界面或能力（`platform.settings.get` / `update`）修改，不在配置文件中。划分如下：

| 设置 | 位置 | 说明 |
|---|---|---|
| 会话超时 `security.session_idle_timeout` / `security.session_absolute_timeout` | 配置文件给默认值，`platform.setting` 中同名键覆盖 | 第 9.2 节 |
| ~~出站白名单 `security.outbound_allowlist`~~ | 配置文件 | **已废弃**（ADR-027）：出站请求默认允许内网地址；保留该项不报错、不生效，启动时记录警告日志（第 16.6 节） |
| 流式出站总超时上限 `security.outbound_max_stream_timeout` | 配置文件 | 未配置时自动取值：启用助手 10m、否则 30s；上限 30m；启动日志记录生效值（第 14.2 节、第 16.6 节、ADR-030） |
| 队列并发 `worker.concurrency.<queue>` | 配置文件 | 与实例规格相关 |
| `history.mask_sensitive` | 配置文件 | 第 7.9 节 |
| 附件 MIME 白名单 `files.mime_allowlist` | 配置文件给默认值，`platform.setting` 中同名键覆盖（字符串数组，元素为小写的 `type/subtype` 或 `type/*`，不带参数，最多 200 项；空数组表示字段未声明 `accept` 时不接受任何上传；每次上传时读取） | 第 13.1.3 节 |
| `assistant.enabled` | 配置文件 | 第 14.2 节 |
| `search.embedding.*` | 配置文件 | 第 13.3 节 |
| 企业分词词典 `search.custom_words` | `platform.setting`（字符串数组，每项 1–32 个字符、不含空白，最多 20,000 项；修改后各实例经 `settings_changed` 重新加载，并为每个应用入队检索重建） | 第 13.2.1 节、ADR-057 |
| 沙箱软件源 `runtime.mirror.npm_registry` / `runtime.mirror.pypi_index` | `platform.setting`（JSON 字符串，http/https 完整地址，不含空白与引号，≤512 字符；未设置时为默认国内源 `https://registry.npmmirror.com` / `https://mirrors.aliyun.com/pypi/simple/`；每次沙箱执行命令时读取并注入环境变量；管理端"运行环境 → 软件源"修改） | 第 20.9.1 节、ADR-418 |
| CIMD 客户端域名白名单 `oauth.cimd_allowed_domains` | `platform.setting`（默认空 = 允许全部） | 第 9.3.3 节 |
| 账号密码登录开关 `auth.password_login` | `platform.setting`（默认开启；只能经 `platform.login.password.set` 修改） | 第 9.1.3 节 |
| 密码策略 `security.password_policy` | `platform.setting` | 第 9.2.1 节 |
| 额度与调用频率（`quota.export_rows_per_day`、`quota.export_rows_per_day.roles`、`quota.bulk_max`、`ratelimit.read_rps`、`ratelimit.write_rps`） | `platform.setting` | 第 8.12 节 |
| MCP 客户端策略 `mcp.client_policy` | `platform.setting` | 第 10.9.3 节 |
| `api_token.enabled`（默认 `true`）/ `allow_mcp`（默认 `true`）/ `max_days`（默认 365）/ `service_max_days`（默认 730）（ADR-080） | `platform.setting` | 第 9.9 节 |
| `assistant.provider` / `base_url` / `api_key`（加密）/ `model` / `max_tokens_per_day` / `max_fix_rounds` / `max_output_tokens`（v2） | `platform.setting` | 第 14.2 节 |
| 构建中应用上限 `app.max_unlaunched_per_user`（v2，默认 5） | `platform.setting` | 第 6.20.8 节 |
| PDF 转换服务 `print.pdf_converter_url` | `platform.setting`（字符串，兼容 Gotenberg 的服务地址，如 `http://gotenberg:3000`；为空时打印只提供浏览器打印；每次打印时读取，经出站客户端调用，超时 30 秒） | 第 10.4.1 节、ADR-087 |
| 计费（第 20.5 节）：`billing.user_daily_limit`（每用户日限额，金额，0 或未设 = 不限）、`billing.carry_over_limit`（组织结转上限，0 = 不结转；仅 org；新账期 org/dept/user 均延续上期预算，ADR-196）、`billing.enforce`（计费拦截总开关，布尔，默认 false = 只计量不拦截，ADR-196）、`billing.default_user_budget` / `billing.default_department_budget`（按需开通账户时的默认月预算，金额；未设 = 该层不限额）、`browser.site_blocklist`（浏览器插件站点黑名单，主机名/后缀数组，第 20.6.5 节） | `platform.setting` | 第 20 章 |
| 站点名称、通知渠道 `notify.channels`、审计保留天数 `audit.retention_days`、`deployment_id` | `platform.setting` | `deployment_id` 由 `init` 生成，只读。`notify.channels` 为数组 `[{name, type: wecom\|dingtalk\|feishu, url, secret?, kinds?}]`：`name` 唯一（1–64 字符），`url` 为机器人 Webhook 的 http(s) 地址，`secret` 是钉钉、飞书的加签密钥（`dek_platform_secrets` 加密保存，`settings.get`、响应与审计中为 `"***"`；更新时传 `"***"` 表示沿用同名渠道已保存的密钥），`kinds` 为推送的通知类别（`approval`、`mention`、`automation`、`system`，省略为全部）。站内通知（`notify.deliver` 任务与 `platform.notification.send`）写入后，每条通知向匹配类别的渠道各推送一次（`notify.channel` 任务，经出站客户端，第 16.6 节） |
| API 组名 `dsl.api_group` | `platform.setting` | 由 `zeokeel init --api-group` 写入，只读，初始化后不可修改（第 5.2.4 节） |
| 内置定时任务时区 `server.timezone` | 配置文件 | 第 11.6 节 |
| KEK `security.kek_file` / `security.kek_files` | 配置文件 | 第 4.4 节 |

- "配置文件给默认值，`platform.setting` 可覆盖" 的项：`platform.setting` 中没有该键时使用配置文件的值。

## 15.2 命令行

| 命令 | 说明 |
|---|---|
| `zeokeel serve` | 启动服务 |
| `zeokeel init --api-group <域名>` | 首次安装：用 `zeokeel_admin` 连接，创建登录角色与平台角色、schema、平台表、`system` 用户、`deployment_id`、API 组名 `dsl.api_group`（必填，初始化后不可修改，第 5.2.4 节）、首个管理员（交互输入或 `--admin-username`、`--admin-password-file`），生成签名密钥。详细步骤见 15.3.2 |
| `zeokeel upgrade` | 平台库结构升级、应用系统表升级、DSL 存储版本转换（用 `zeokeel_admin` 连接；应用 schema 的操作经成员关系链 `zeokeel_admin` → `zeokeel_migrator` → 应用角色 `SET ROLE` 执行，15.4）；读取配置文件中的 `search.embedding`，配置了嵌入接口时为各应用执行 `semantic.EnsureTable`（第 13.3 节）；`--dry-run` 只打印将执行的变更 |
| `zeokeel doctor` | 检查项见 15.2.1 |
| `zeokeel runtime doctor` | 用户隔离运行时的环境自检（第 16.7 节、ADR-148）：内核支持 user namespace 与 cgroup v2、`/etc/subuid` 可映射、容器 capability 集合是否足够、沙箱根文件系统可解压、`/var/lib/zeokeel/users` 可写且属主正确。只读，不修改任何状态；任一必需项失败时非零退出并给出处置建议。`runtime.enabled` 为真但本命令失败时，`zeokeel serve` 启动后**自动禁用沙箱并在 `/admin/runtime` 显式提示**，不静默降级 |
| `zeokeel runtime rootfs import <tar>` / `list` | 离线导入沙箱根文件系统发布物（ADR-225）：计算 sha256 → 安全解压到 `runtime.rootfs_dir/<sha256>/`（拒绝路径穿越/设备文件，属主归一 root、去 setuid 与组/他人写）→ 写导入记录 `rootfs/.imports/<sha256>.json`；已导入则提示并跳过。输出包含版本、内容（Debian/Node/Python）、缺失的必需工具与「是否已生效 / 需要写入的 `runtime.base_image`」。`list` 列出全部镜像并标出当前使用的一个。需 root；不需要 docker 与网络 |
| `zeokeel connector import <tar>` / `list` | 离线导入连接器发布物（ADR-382，第 23.5.1.1 节）：校验 sha256 与每个包的 `connector.yaml`、二进制，整包通过才落盘到 `connectors.dir/<名称>/<版本>/` 并把 `current` 指向新版本；任何一个包不合法则整包拒绝、不改动现有连接器。已导入的版本跳过解压。`list` 列出各连接器及其版本并标出当前版本。不需要网络与数据库；`zeokeel runtime doctor` 含"connectors"检查 |
| `zeokeel runtime gc` | 回收无引用的用户运行时目录与过期快照（P1）：删除 `state = absent` 的 `upper/`，按 `platform.user_runtime.last_active_at` 清理超过配置保留期且 `workspace/` 已被用户确认删除的运行时；`--dry-run` 只打印将删除的路径 |
| `zeokeel version` | 版本、提交、构建时间、支持的 PG 范围、DSL 版本 |
| `zeokeel dsl validate <目录> [--api-group <域名>]` | 离线校验 DSL；默认接受任意组名，指定 `--api-group` 时只接受该组名（第 5.2.4 节）。输入为第 5.3.3 节的导出目录（递归读取 `*.yaml` / `*.yml`，按 kind 顺序拼接；Script 的 `sourceFile` 读入同目录的脚本文件）或单个多文档 YAML 文件；按全部功能（全部里程碑的 kind 与特性）校验，不连接数据库，因此不检查跨应用引用与其他应用的能力。逐条打印诊断 `<文件>:<行>:<列>: 错误 / 警告：…`，有错误时非零退出 |
| `zeokeel dsl convert --to <版本> <目录>` | 离线转换 DSL 版本（如 `--to v1`；组名保持不变，第 5.2.2 节） |
| `zeokeel dsl schema --out <目录>` | 导出各 kind 的 JSON Schema（按本部署的 API 组名生成；以 `database.url` 连接，只读读取 `dsl.api_group`）。文件名为 `<kind 小写>.schema.json` |
| `zeokeel dsl export <app> --out <目录>` | 导出应用当前发布版本的 DSL：每个资源一个 YAML 文件，内容为保存时的原始文本（`dsl_version.sources`，保留注释和键顺序），目录结构见第 5.3.3 节（`--out` 即该结构的根目录，必须不存在或为空；Script 的 `source` 另存为 `scripts/<name>.js`）。使用 `database.migrator_url` 连接，以应用 migrator 角色在只读事务中读取 |
| `zeokeel dsl apply <目录> --server <URL> --app <key> [--token-file <文件>] [--plan-only] [--publish] [--max-risk medium] [--write-ids] [--create --name <名称>]` | 经开放 API 把 Git 目录中的 DSL 推送到某个部署的应用（ADR-097，第 15.13 节）：读取目录（与 `dsl validate` 同一读取函数）→ 读取服务端基线（草稿，没有时为发布版本）→ `<app>.dsl.draft.validate`（候选：每个文件一项 `sources`，基线中目录里没有的资源列入 `remove`）→ `draft.save`（按资源保存，`ifContentHash` 为基线哈希；缺少的稳定 ID 沿用基线或新分配）→ `draft.plan`，打印摘要、风险与计划。`--publish` 且计划可执行、风险不超过 `--max-risk`（`low`/`medium`/`high`/`critical`，默认 `medium`）时调用 `dsl.publish {contentHash}`；风险超过时非零退出（草稿保留）。发布需要人工确认（428）时打印 `confirmUrl`，以**退出码 3** 结束。`--write-ids` 把服务端草稿中的稳定 ID 写回目录中的文件（只补缺少的 ID，保留注释与键顺序）。`--create` 应用不存在时以目录内容组成 v1 导出包调用 `platform.app.import` 新建（保留目录中的稳定 ID；需要平台管理员令牌），等待应用就绪后照常生成计划。令牌取自 `--token-file`（去掉首尾空白），否则取环境变量 `ZK_TOKEN`——它是 CLI 的运行参数，不是配置项，因此不用 `ZEOKEEL_` 前缀（15.1.1）。令牌需要 `app:<key>:admin` scope（第 8.2 节）；API 令牌属于外部通道，应用的 MCP 接入阶段（第 10.9.3 节）须为 `write_confirm` 或 `write`，只读阶段下保存草稿返回 `forbidden` |
| `zeokeel app export <key> --out <文件>` | 导出应用：DSL + 数据 + 附件，生成 `.zeokeel.tar.zst`（v2，`internal/schema/bundle`）：zstd 压缩的 tar，条目依次为 `manifest.json`（`{format: "zeokeel.app-bundle/v2", app: {key, name}, apiGroup, versionNo, exportedAt, entries}`，`entries` 按出现顺序列出其余条目的路径、类型、长度、SHA-256 与行数）、`dsl.yaml`（当前发布版本保存时的原始多文档 YAML，含稳定 ID）、`files.jsonl`（就绪附件的元数据与记录关联）、`blobs/<sha256>`（附件内容，按哈希去重）、`tables/NNN-<对象 ID>.jsonl`（每对象一张表，按引用拓扑排序；每行一条记录：保留记录 ID 与系统列，加密字段为明文、不含盲索引列）、`m2m/NNN-<对象 ID>-<字段 ID>.jsonl`、`counter-NNN.jsonl`（编号计数器）。数据在应用 migrator 角色的一个 `REPEATABLE READ, READ ONLY` 事务中以 `COPY (…) TO STDOUT (FORMAT json)` 读取（SQL 由 data 模块生成）。CLI 以 `system` 用户执行 `platform.app.export`，等待导出任务完成（由运行中的 `zeokeel serve` 的 worker 执行），再按任务结果的 `sha256` 从附件存储复制文件到 `--out` 并校验；未启用附件存储时写出 v1 兼容包。v1 兼容包为 UTF-8 JSON 文本 `{format: "zeokeel.app-bundle/v1", app: {key, name}, apiGroup, versionNo, exportedAt, dsl}`，只含 DSL |
| `zeokeel app import <文件> --admin <用户名> [--key <新 key>]`；`zeokeel app import <文件> --into <key> --admin <用户名> [--replace-draft]` | 导入应用；DSL 的组名改写为本部署的组名（第 5.2.4 节）。能力 `platform.app.import` 校验导出包（格式标识、DSL 可解析、恰有一个 Application），把组名与应用 key 改写后作为初始 DSL 入队建库任务（6.19.1，首次发布即导入的 DSL）；无效导出包同步返回 `validation_failed`。v2 导出包另在同一事务中入队 `app.import_data`：应用仍为 `provisioning` 时每 3 秒重试（不计失败次数），建库任务失败则放弃；应用可用后逐条目导入——附件写入新应用的存储与 `files` / `file_link`，业务表要求为空，记录 ID 与系统列保留，加密字段用新应用 DEK 重新加密并重算盲索引，本部署不存在的用户（创建人、负责人、用户字段等）映射为 `system`，尚未导入或自引用的可空引用先置空、全部导入后回填，计数器取较大值；结果为 `{tables, rows, files}`；完成后入队 `app.search_reindex`（队列 `backfill`），逐条执行与 `search.index` 相同的重建（全文索引，语义检索开启时同步向量），结果 `{records}`。CLI 读取导出包：v1 以 `content` 执行同一能力；v2 以其中的 DSL 组成 v1 兼容包执行能力（同样的校验、改写与平台审计），把导出包暂存到新应用的附件存储并入队同一个 `app.import_data`（与能力共用导入函数，完成后删除暂存对象）。CLI 必须用 `--admin` 指定一个已存在的用户（用户名不区分大小写），以其身份执行能力，建库任务把该用户绑定为新应用的 `rol_admin`；未指定时报错拒绝，避免导入出没人能访问的应用（能力调用时发起人即为管理员）；`--key` 省略时使用导出包中的应用 key。任务由运行中的 `zeokeel serve`（含 worker 角色）执行，CLI 打印任务 ID 后返回、不等待。未导出：记录历史、评论、审批与流程实例、部门关联。**`--into`（升级导入，ADR-097）：** 以 `--admin` 用户执行 `platform.app.import {targetApp, content, replaceDraft?}`（第 6.19.3 节；v2 导出包只取 DSL），把导出包的 DSL 存为已有应用的草稿并打印诊断或迁移计划与回收站保留天数；不导入数据、不发布，不能与 `--key` 同时使用 |
| `zeokeel files migrate --from local --to s3` | 附件迁移（第 13.1.1 节）：逐个应用（`active`、`disabled`）复制 `uploading` / `ready` / `orphan` 行引用的对象，读取时校验 SHA-256 与大小、写入后读回再校验；目标已有且哈希正确的跳过，可重复执行；成功的对象把 `files.backend` 列改为目标后端；有失败项时列出并非零退出。完成后切换配置 `files.backend` 并滚动重启 |
| `zeokeel rotate-kek --new-kek-file <文件>` | 轮换主密钥（P1）：用新 KEK 重新加密 `platform.data_key` 中的全部 DEK 并更新 `kek_version`。前提：全部实例已滚动更新为 `security.kek_files` 同时含新旧版本；完成后再滚动删除旧版本（第 4.4 节）。`--new-kek-file` 必须与 `security.kek_files` 中版本号最大的一项一致（否则拒绝）；在一个事务中（`database.url`）重新包裹 `kek_version` 不是该版本的全部 DEK。没有对应的运行时能力 |
| `zeokeel user reset-password <用户名> [--password-file <文件>]` | 紧急重置管理员密码（需要 `zeokeel_admin`）：新密码来自 `--password-file` 或交互输入两次，按 `security.password_policy` 校验（服务账号与 `system` 拒绝）；同一事务中写入 argon2id 哈希、清除登录失败计数与锁定、删除该用户全部会话并吊销其刷新令牌，并重新开启账号密码登录（`auth.password_login`，第 9.1.3 节，ADR-423） |

**`zeokeel_admin` 连接：** `init`、`upgrade`、`user reset-password` 以 `zeokeel_admin` 连接，其余命令与 `serve` 不使用它。连接信息**不在配置文件中**（运行时不持有 `zeokeel_admin` 凭据，第 4.2 节），只由这三个命令的参数提供：

| 参数 | 说明 |
|---|---|
| `--admin-url <连接串>` | 必填。`zeokeel_admin` 的连接地址，如 `postgres://zeokeel_admin@db:5432/zeokeel?sslmode=verify-full`；**不得**包含密码（含密码时拒绝执行，避免密码出现在进程列表与 shell 历史中） |
| `--admin-db-password-file <路径>` | `zeokeel_admin` 的密码文件；省略时在终端交互输入（不回显），非交互环境下省略时报错 |

- `ZEOKEEL_` 前缀的环境变量全部属于配置项（15.1.1），因此不为这两个参数提供环境变量。`init` 的 `--admin-username`、`--admin-password-file` 是首个**平台管理员**（业务用户）的账号，与数据库登录角色 `zeokeel_admin` 无关。

### 15.2.1 `zeokeel doctor` 检查项

| 检查 | 失败时 |
|---|---|
| PG 版本 ≥ 19.0 | 错误 |
| 平台库结构版本与二进制兼容（第 3.5 节、15.4） | 错误 |
| 三个登录角色（`zeokeel_admin`、`zeokeel_migrator`、`zeokeel_runtime`）的密码为 SCRAM 格式（`pg_authid` 不可读时检查 `password_encryption = scram-sha-256`） | 错误 |
| 角色属性：`zeokeel_admin`、`zeokeel_migrator` 具有 CREATEROLE 与 BYPASSRLS；`zeokeel_runtime` 不具有 BYPASSRLS、CREATEROLE、CREATEDB、SUPERUSER；`zeokeel_app_<key>_owner`、`zeokeel_app_<key>_migrator` 具有 BYPASSRLS，其余功能角色都不具有 | 错误 |
| 成员关系：第 4.2 节要求的 `INHERIT FALSE, SET TRUE` 授权齐全（含 `zeokeel_migrator` → `zeokeel_admin`），`zeokeel_migrator` 是 `pg_read_all_stats` 的成员，且没有多余的成员关系 | 错误 |
| 同集群单部署：`pg_roles` 中全部 `zeokeel_` 前缀角色都属于本部署——即固定角色名（`zeokeel_admin`、`zeokeel_migrator`、`zeokeel_runtime`、`zeokeel_platform_*`），或 `zeokeel_app_<key>_*`、`zeokeel_sql_<key>`、`zeokeel_bi_<key>` 且 `<key>` 在本库 `platform.app` 中（ADR-013） | 错误 |
| 连接数预算：所有实例全部连接池上限之和 ≤ `max_connections` × 70%（第 4.3 节；migrator-lock 按 `roles` 含 `worker` 的实例计 1 条、其他实例计 0 条） | 警告 |
| 共享文件目录可读写（多实例本地存储时） | 错误 |
| 实例时钟不超前：`platform.instance.last_seen`（实例以本机时间写入）晚于数据库当前时间 2 秒以上的实例列为时钟超前。时钟落后与心跳延迟无法区分，不单独检查，由 `last_seen` 过旧（15.8 "实例失联"）间接发现 | 警告 |
| KEK 可用：配置中的 KEK（`kek_file` 或 `kek_files` 中对应 `kek_version` 的版本）能解密全部 DEK | 错误 |
| 各应用快照可加载 | 错误（逐个应用列出） |
| `platform.setting` 中存在合法的 `dsl.api_group`（第 5.2.4 节），且 `platform.data_key` 中存在 `dek_platform_hmac` 与 `dek_platform_secrets`（第 4.4 节） | 错误 |
| 未配置独立文件域名 `files.public_url`（附件使用同源 `/files/*`，第 13.1.5 节） | 提示 |
| PG 19 升级提示：`pg_database.datlocprovider` 不是 libc（`c`）且平台库记录的上次 PG 大版本 < 19 时，提示重建 `search_doc`（第 2.1.1 节） | 警告 |
| 分区维护：分区表未来 3 个月的分区存在（15.10） | 警告 |
| 表膨胀率 > 30% 的表（15.5） | 提示 |
| 应用负责人卫生（`app_owner_hygiene`，ADR-227）：列出负责人（`rol_admin`）超过 3 人、经用户组或部门授予负责人、或没有负责人的 `active` 应用，建议改用应用开发者 / 业务管理员或由平台管理员 "接管应用" | 警告（逐个应用列出原因） |
| 平台审计哈希链（第 10.8.1 节，M5）：校验末尾 10000 条；未启用（迁移 0004 未执行）时提示，有未入链的记录时警告 | 错误 |
| `--after-restore`：`active`、`disabled` 应用的 `files` 中 `ready` 状态的文件在当前 `files.backend` 存储中都存在（15.5） | 错误（逐个文件列出） |
| `--after-restore`：`runtime.enabled = true` 时，`platform.user_runtime` 登记过的每个用户在 `runtime.users_dir` 下有工作区目录或磁盘镜像 `.disks/<user>.img`（检查项 `workspaces`，ADR-298）；`users_dir` 不存在为错误，个别用户缺失为警告并逐个列出（可能已按保留期回收）；未启用为提示 | 错误 / 警告 |
| 用户隔离运行时前置（仅 `runtime.enabled = true` 时检查，等价于 `zeokeel runtime doctor`，第 16.7 节）：user namespace 可用、cgroup v2 已挂载且委派可写、`/etc/subuid` 与 `/etc/subgid` 含配置区间、沙箱根文件系统存在、`/var/lib/zeokeel/users` 可写 | 错误（列出缺项；`runtime.enabled` 为真时失败会导致沙箱被禁用） |

## 15.3 安装

### 15.3.1 部署形态

| 形态 | 交付物 |
|---|---|
| 单机 | 二进制 + systemd unit；或 `docker compose`（zeokeel + postgres:19） |
| 多实例 | 容器镜像 + 负载均衡（无需会话粘滞）+ 企业 PG 高可用集群 + 共享文件系统或 S3 |
| Kubernetes（P1） | Helm chart |
| 离线 | 离线综合包 `zeokeel_<版本>_offline_linux_<arch>.tar.gz` 包含二进制、镜像 tar、前端资源（已内嵌）、jieba 词典；另提供独立二进制包与离线镜像包；不需要访问外网 |

### 15.3.2 首次安装步骤

1. 准备 PostgreSQL 19。由**超级用户**创建登录角色 `zeokeel_admin` 与数据库 `zeokeel`（`zeokeel_admin` 需要 BYPASSRLS：PG 16 起只有自身具有 BYPASSRLS 的角色才能创建带 BYPASSRLS 的角色）：

   ```sql
   SET password_encryption = 'scram-sha-256';
   CREATE ROLE zeokeel_admin LOGIN CREATEROLE BYPASSRLS PASSWORD '<安装人员设定>';
   CREATE DATABASE zeokeel OWNER zeokeel_admin;
   GRANT pg_read_all_stats TO zeokeel_admin WITH ADMIN OPTION;   -- 供 init 转授 zeokeel_migrator（迁移预检读取 pg_stat_activity，第 6.6.4 节）
   ```

   不要收回数据库的 `TEMP` 权限（PostgreSQL 默认授予 PUBLIC）：漂移检测与迁移预演需要建临时表（ADR-019）。

   `pg_hba.conf` 中平台的三个登录角色使用 `scram-sha-256` 认证方法。`init`、`upgrade` 与运行时都不再需要超级用户（DBA 执行 PG 大版本升级等运维操作除外）。
2. 生成 KEK：`openssl rand -base64 32 > kek`。
3. 编写配置文件。
4. `zeokeel init`（以 `zeokeel_admin` 连接，全部步骤在一个事务中，失败则整体回滚）：
   1. 校验 `--api-group`（必填；合法 DNS 名、小写、至少含一个 `.`、≤ 63 字符，第 5.2.4 节），不符时拒绝执行。检查同集群单部署：存在 `zeokeel_migrator`、`zeokeel_runtime` 或任何 `zeokeel_platform_*` / `zeokeel_app_*` 角色时拒绝执行（ADR-013）。
   2. `REVOKE ALL ON SCHEMA public FROM PUBLIC`。
   3. 创建 `zeokeel_migrator`（LOGIN、CREATEROLE、BYPASSRLS）并 `GRANT CREATE ON DATABASE zeokeel TO zeokeel_migrator`、`GRANT pg_read_all_stats TO zeokeel_migrator`、`GRANT zeokeel_migrator TO zeokeel_admin WITH INHERIT FALSE, SET TRUE`（`upgrade` 经由它到达应用角色，15.4）；创建 `zeokeel_runtime`（LOGIN，无其他属性）。密码随机生成，以 SCRAM 方式设置。
   4. 创建平台功能角色 `zeokeel_platform_owner`、`zeokeel_platform_rw`（NOLOGIN）；`GRANT zeokeel_platform_owner TO zeokeel_admin, zeokeel_migrator WITH INHERIT FALSE, SET TRUE`（`zeokeel_admin` 作为创建者只自动获得 ADMIN OPTION，需显式授予 SET 才能在 `init` / `upgrade` 中 `SET ROLE`）；`GRANT zeokeel_platform_rw TO zeokeel_runtime WITH INHERIT FALSE, SET TRUE`（第 4.2 节）。
   5. 创建 schema `platform`（属主 `zeokeel_platform_owner`），以 `zeokeel_platform_owner` 执行平台库迁移，按第 4.5 节授权给 `zeokeel_platform_rw`。
   6. 写入种子数据：`system` 用户（固定 ID `00000000-0000-7000-8000-000000000001`，`is_service = true`，不能登录）、`platform.setting` 的 `deployment_id`（ULID）与 `dsl.api_group`、首个平台管理员、DEK `dek_platform_hmac`（平台签名密钥）与 `dek_platform_secrets`（第 4.4 节）、首个令牌签名密钥（私钥用 `dek_platform_secrets` 加密，第 9.3.5 节）、`pg.last_major_version`（当前 PG 大版本，见 15.4）。
   7. 输出 `zeokeel_migrator`、`zeokeel_runtime` 的随机密码（只显示一次），或用 `--migrator-password-file`、`--runtime-password-file` 写入指定文件。
   - 应用的功能角色不在 `init` 中创建：创建应用时由 `zeokeel_migrator` 创建并授予成员关系（第 6.19 节）。
5. `zeokeel doctor`。
6. `zeokeel serve`。
7. 配置反向代理：主域名（配置了独立文件域名 `files.public_url` 时另加文件域名虚拟主机），TLS 终止；转发 `X-Forwarded-For`、`X-Forwarded-Proto`。

### 15.3.3 用户隔离运行时的安装前置（仅 `runtime.enabled = true`）

**默认关闭。** 关闭时本节的宿主要求全部不适用，部署形态与第 15.3.1 节完全一致——这是产品的主交付形态（ADR-148）。启用用户隔离运行时（第 20.2 节）需要满足下列前置，缺任一项时 `zeokeel runtime doctor` 失败、沙箱被自动禁用。

| 前置 | 要求 |
|---|---|
| 宿主操作系统 | Linux。**不支持** Windows 容器；macOS Docker Desktop 与无 `SYS_ADMIN` 的强化容器**不支持**——此时助理退回「只对话 + 调能力」模式，不报错退出 |
| 容器权限 | **启用 `runtime.enabled=true` 的前置阻断项**：容器必须改为 root 启动；`security_opt: [seccomp=unconfined]`；`cap_add` 基础为 `SYS_ADMIN, MKNOD, SETUID, SETGID, CHOWN, DAC_OVERRIDE, FOWNER, FSETID, KILL`；**默认网络接入（`runtime.egress.network=auto`）另需 `NET_ADMIN` 与 `ip`/`nft` 工具**；沙箱根文件系统另行导入（见下行，不随镜像）。当前 `deploy/Dockerfile` 默认阶段仍是 distroless nonroot、未含这些工具/cap，**未完成镜像/编排改造前不得以 `auto` 启用运行时**：保持 `runtime.enabled=false`（默认主交付形态）或显式 `network=off`（回退环回代理并告警；不得声称强制出网/完全开放经代理）。**禁止 `--privileged`**（第 16.7 节） |
| 内核能力 | user namespace（`/proc/sys/user/max_user_namespaces` > 0）、cgroup v2 已挂载且可委派、`/etc/subuid` 与 `/etc/subgid` 覆盖配置的 `runtime.uid_range`（默认 `100000–165535`）；当前实现通过 userns 单映射 `0→host_uid` + workspace 递归 `Lchown` 切换属主（同用户并发会话需串行化；idmapped mount 尚未验证/未要求） |
| 卷 | `/var/lib/zeokeel/users` 挂为**可写卷**（根文件系统仍保持 `read_only: true`），属主为 uid 池中首个可用 uid 所属组，**不是**镜像内的 65532 |
| 沙箱根文件系统 | **平台发布物**（ADR-225）：与主程序同版本发布 `zeokeel-rootfs-<日期>.tar` + `.sha256`（Debian trixie slim + bash/python3/pip/node 26/curl/git/jq 等 + `/usr/local/bin/zeokeel-call`）。**运行时自研、不依赖 docker**：客户机无需 docker 与外网，把 tar 拷入内网后执行 `zeokeel runtime rootfs import <tar>`（解压到 `runtime.rootfs_dir/<sha256>/`，属主 root、0755），`zeokeel runtime rootfs list` 查看；`runtime.base_image` 留空且只有一个镜像时自动使用，多个时按 import 的提示写入 `runtime.base_image`。发布方用 `deploy/rootfs/build-rootfs.sh`（bootstrap：官方 Debian rootfs + chroot apt + Node 官方二进制，来源与 sha256 锁定在 `deploy/rootfs/sources.lock`）构建；其许可证与第三方声明并入 SBOM（第 17.4 节） |
| 数据盘 | ≥ 2TB（按 500 用户 × 2GB × 2 冗余估算）；`workspace` 不随重置清空，需单独纳入备份（第 15.5 节） |
| 自检 | 安装第 5 步与升级后都执行 `zeokeel runtime doctor`；失败时不得以 `runtime.enabled = true` 启动。当前 `doctor` 复用 `sandbox.Probe`（会短暂创建/清理临时目录、staging 挂载与 cgroup 探测目录，不是严格只读）；`egress-network` 已升级为**实际校验**：`network=off` → WARN（仅 HTTP(S)_PROXY 注入，不能声称强制）；`auto` 且 `NetworkProbe` 通过 → OK（默认接入；失败自动回退并告警；只有实际成功且无回退告警才可声称强制）；缺 `CAP_NET_ADMIN`/`ip`/`nft` → ERROR（列缺失项与处置，不能声称）；`egress` 展示 `network` 模式、全局代理来源与分配器首会话示例（网关/端口/veth/nft 表），实际每会话网关/端口见引擎日志与注入的 `HTTP_PROXY`；非法兜底代理 env 单列 `egress-proxy` 错误；`disk` 行（ADR-269）报告磁盘配额模式：`image` 可用 → OK「硬限制：每用户磁盘镜像」；`auto` 退回 `measure` → WARN「磁盘配额为软限制」+ 原因（缺 `/dev/loop-control`/容器未放行 loop 设备、缺 `e2fsprogs`）与处置；显式 `image` 不可用 → ERROR；显式 `measure` → INFO |
| 资源视图与磁盘镜像 | 沙箱内 `free`/`nproc`/`df` 显示分配给本次执行的内存、CPU 与磁盘配额（第 20.2.2 节，ADR-268/269）。`image` 模式需要宿主 `e2fsprogs`（`mkfs.ext4`、`resize2fs`、`e2fsck`）与 loop 设备：容器部署需放行 `/dev/loop-control` 与 `/dev/loop*`（`device_cgroup_rules: ['b 7:* rmw', 'c 10:237 rmw']`）并在镜像中安装 `e2fsprogs`，否则 `auto` 自动退回软限制（sandbox 镜像与 compose 叠加已默认具备；Kubernetes 见下表「磁盘硬限制」，ADR-298）。镜像文件在 `users_dir/.disks/`，属于用户数据，按 `users_dir` 一并备份（镜像由服务进程常驻挂载，在线复制只是崩溃一致：停服后复制或文件系统快照，见 15.5，ADR-298；数据盘容量按「用户数 × disk_mb」规划，稀疏文件只占实际用量）。系统状态页「运行环境」卡显示磁盘配额是硬限制还是软限制 |
| 出网代理 | 仅在上述前置满足且 `egress.network=auto` 实际成功（`NetworkProbe` 通过、无回退告警）时，沙箱出网**完全开放**但强制经平台代理（第 20.2.6 节），无需客户配置白名单；代理进程随 `serve` 启动，无独立端口对外暴露。未满足前置时只能是 `network=off` 环回回退模式，不对外承诺强制代理 |
| 计费前置 | 默认只计量不拦截（`billing.enforce=false`，ADR-196）：Agent 与构建/数据助手的模型调用都写 `usage_record`，无价目按 0 元记录，不需要任何前置。开启拦截前先设置组织预算（`platform.billing.account.set_budget`，ownerType=org）与所用模型的价目；之后账期按平台时区自然月在预扣时自动开通（延续最近一期预算），部门/用户可用默认预算设置统一开通。`zeokeel doctor` 的「用量与计费前置」检查会报告缺失项。e2e 夹具不再预置计费数据 |
| 计费对账告警 | 生产监控应消费 `platform.audit` 中 `capability_id = 'platform.billing.settle' AND outcome = 'error'` 的记录（模型已成功返回但费用结算最终失败，1h 后预扣可能按 0 回收；记录含 usageRecordId/reservedMicros/inputTokens/outputTokens，Agent 另含 taskId；助手可按 usageRecordId 关联 usage_record 的 user/app/conversation/purpose），触发告警并人工对账/重算（第 20.5.6 节 H2 残余） |
| 流量记录存储 | `platform.sandbox_egress` 保留 180 天按月分区。按 500 用户、每任务 20–50 行估算约 **200 万行/年**，随 `zeokeel upgrade` 的既有分区维护一并预建；纳入第 15.5 节的备份对象 |

**交付文件与运维（2026-12-15，ADR-187～190）**：

| 项 | 说明 |
|---|---|
| 镜像 | 默认镜像不变（nonroot，沙箱不可用）。启用沙箱用 sandbox 变体（`docker buildx build -f deploy/Dockerfile --target sandbox …`：root、iproute2/nftables、subuid）；rootfs **推荐不打进镜像**，`/var/lib/zeokeel` 挂持久卷后由管理员 `zeokeel runtime rootfs import` 导入（升级 rootfs 不必重建镜像）。仍可用 `--build-arg ROOTFS_TAR=<zeokeel-rootfs-日期.tar>` 在构建期解压（ADR-189，便利选项）。非容器部署（二进制 + systemd）同样适用 |
| 编排 | compose：`docker compose -f docker-compose.yaml -f docker-compose.sandbox.yaml …`（root、cap_add 含 `NET_ADMIN`、`seccomp=unconfined`、`apparmor=unconfined`、`cgroup: private`、users 卷）；Helm：`runtime.sandbox.enabled=true`（`usersClaim` 指定工作区 PVC，留空为 emptyDir 仅供试用） |
| doctor 新增项 | `image`（以 nonroot 运行时报错并指向 sandbox 镜像/叠加文件/Helm 开关）、`apparmor`（AppArmor 强制配置会拒绝挂载，给出 `apparmor=unconfined`/`appArmorProfile: Unconfined`）、`users-traverse`（`runtime.users_dir` 各级父目录须允许其他用户进入，否则沙箱用户无法进入工作区） |
| 定时维护 | `zeokeel serve` 启动时与每 5 分钟：到期运行时回收、`RuntimeGC`（含出网记录保留期）、清理崩溃遗留的执行目录/暂存挂载/空 cgroup（> 1 小时）、刷新磁盘占用；结果写日志（`运行时维护`），无需外部 cron |
| 磁盘上限 | `runtime.limits.disk_mb` 由平台测量强制（会话可写层 + 本人 workspace 合计），满时拒绝新执行并提示员工清理；员工在助理界面可见用量（`platform.runtime.mine`），管理员在 `/admin/runtime` 列表可见每个运行时的已用/上限 |
| 出网拦截 | 沙箱不能访问宿主环回、宿主网卡地址、云元数据、其它沙箱网关、平台数据库与监听地址（20.2.6.x）；其余内网照常可达 |
| 磁盘硬限制（ADR-298） | sandbox 镜像安装 `e2fsprogs`；compose 叠加默认 `device_cgroup_rules: ['b 7:* rmw', 'c 10:237 rmw']` 并映射 `/dev/loop-control`（宿主缺该节点时容器无法启动：`modprobe loop` 或删去映射退回软限制）；Kubernetes 无 `device_cgroup_rules` 且禁止 privileged，hostPath 不能绕过设备 cgroup：默认软限制，可选由节点设备插件把 loop 设备暴露为扩展资源并设置 `runtime.sandbox.diskImage.deviceResource`（Pod 申请 1 个，节点预建足够的 `/dev/loopN`），未经真实集群验证 |
| 上线验收（ADR-298） | 开启前由**非作者验收人**执行真实部署验收并签字（`docs/user/sandbox-acceptance.md`）：`deploy/acceptance/sandbox-compose.sh`（前置 → `docker compose … run --rm zeokeel runtime doctor` → 启动 → 宿主侧隔离检查）与 `sandbox-kind.sh`（kind/k3s，Kubernetes ≥ 1.30：`helm … --set runtime.sandbox.enabled=true` → `kubectl exec … runtime doctor` → Pod 安全上下文），两者都检查 `cgroup: private`/Pod 内 cgroupfs 可写性与镜像架构（arm64）；沙箱内负向用例 `escape-cases.sh`（环回、云元数据、平台数据库、其它沙箱网关、`/proc/sys`、mount、宿主机密文件、capability/NoNewPrivs、unshare、进程可见性、`free`/`nproc`/`df` 配额、pids、OOM、ENOSPC）由宿主脚本放入验收账号工作区、验收人在助理对话中让助理执行、宿主脚本回收结果（平台没有命令行执行沙箱命令的入口）。脚本只使用事先准备的镜像，不制作镜像；通过前试点不开助理电脑 |
| CI（ADR-298） | `.github/workflows/ci.yml` 的 `test-sandbox-root`：ubuntu 虚机上 `sudo` 运行 `go test -tags ne ./internal/sandbox/` 与 `./internal/platform/ -run 'TestSandboxEngine\|TestRuntime'`（0755 的 `TMPDIR`/`GOTMPDIR`/`ZEOKEEL_SANDBOX_TESTDIR`）；真实 rootfs 用例只在夜间/手动触发时以 `build-rootfs.sh` 现场产出（`ZEOKEEL_TEST_REAL_ROOTFS`）；关键真实用例被跳过即失败。暂不列入 build 的 needs。CI 不能代替上一行的部署验收 |

**降级与回退**：`runtime.enabled` 改回 `false` 并重启即可完全退回受限脚本形态；`/var/lib/zeokeel/users` 保留不删（`zeokeel runtime gc` 另行回收），已产生的任务卡转为 `blocked` 并提示用户，不丢数据。

## 15.4 升级

- 平台版本号：语义化版本。同一大版本内保证 DSL 兼容、平台库可在线升级。
- 升级步骤：备份 → `zeokeel upgrade --dry-run` → `zeokeel upgrade` → 滚动重启实例。
- 前端随二进制发布：浏览器中打开着的旧页面由 Service Worker 发现新版本并提示 "有新版本 · 刷新"（第 12.14 节，ADR-433）；Service Worker 不缓存任何内容，升级后无需清理浏览器缓存。反向代理不要缓存 `sw.js`、`*.webmanifest` 与 `index.html`（平台返回 `Cache-Control: no-cache`，代理应遵从）；`/assets/*` 带内容哈希，可长期缓存。可安装应用要求 HTTPS（`server.public_url` 为 https，或本机 `localhost`）。
- 平台库迁移规则：
  - 迁移文件只增不改（`migrations/platform/NNNN_*.up.sql`），按版本号顺序执行，记录校验和；
  - 每个迁移必须与**同一大版本内任一更早小版本的二进制**兼容（滚动升级期间新旧实例并存；也允许回滚到同一大版本内的任一更早小版本），即只做加法；删除类变更推迟到下一个大版本；
  - 二进制启动时（第 3.5 节第 3 步）：平台库版本低于二进制要求则拒绝启动；平台库版本高于二进制要求、且属于同一大版本时允许启动；属于更高的大版本时拒绝启动。
  - **平台库结构版本与大版本的对应：** 结构版本即已执行的最大迁移版本号 `NNNN`（`platform.schema_migration.version`）；所属大版本 = 版本号 ÷ 1000（整除）。例如 `0001`–`0999` 属于大版本 0，`1000`–`1999` 属于大版本 1。新的平台大版本的第一个迁移从下一个千位开始编号（可以跳号）；同一千位内迁移从小到大连续执行。二进制要求的版本 = 其内嵌的最大迁移版本号，"同一大版本" 按上述整除比较。
  - 已执行的迁移按文件内容校验和比对，与二进制内嵌文件不一致时拒绝启动（迁移文件只增不改）。
- **PG 大版本记录：** `platform.setting` 的只读键 `pg.last_major_version`（整数，`server_version_num / 10000`）记录平台上次确认的 PG 大版本，由 `zeokeel init` 写入、`zeokeel upgrade` 更新为当前值（更新前若发生了需要重建 `search_doc` 的大版本跨越，先按第 2.1.1 节入队重建）；`zeokeel doctor` 的 PG 19 升级提示（15.2.1）据此判断。能力 `platform.settings.update` 不能修改它（同 `deployment_id`）。
- 应用库的结构由迁移引擎管理，平台升级不直接修改业务表；系统表（`app_<key>_sys`）的变更与 DSL 存储版本转换后的重新发布作为平台迁移的一部分，对每个应用执行。`zeokeel_admin` 不是应用角色的成员（应用角色由 `zeokeel_migrator` 创建并只授予它自己），`init` 把 `zeokeel_migrator` 以 `INHERIT FALSE, SET TRUE` 授予 `zeokeel_admin`（第 4.2.4 节），`zeokeel_migrator` 对应用角色同样是 `SET TRUE` 成员；PG 按成员关系链判定 `SET ROLE` 权限，因此 `upgrade` 在事务中直接 `SET LOCAL ROLE zeokeel_app_<key>_owner`（DDL）或 `zeokeel_app_<key>_migrator`（数据）执行，不需要应用角色的凭据。
- **应用系统表升级：** 新建应用直接按当前 DDL 建系统表；已存在的应用由 `zeokeel upgrade` 对每个应用以 `SET LOCAL ROLE zeokeel_app_<key>_owner` 执行一组**可重复执行**的升级语句（`ADD COLUMN IF NOT EXISTS` 等，随二进制发布，实现为 `internal/schema/sysdb` 的 `upgrade.sql` / `UpgradeSystemTables`），并补建审计哈希链。新增系统表列必须带默认值或允许 NULL，使旧实例在滚动升级期间仍能写入。已登记的升级：`flow_instance.state jsonb NOT NULL DEFAULT '{}'`（第 11.3 节）。**测试环境同样升级（ADR-102）：** 有测试环境（`test_env_status` 不为 `none`）的应用，`upgrade` 在正式版之后对 `<key>@test` 执行同一组升级语句（只补系统表，不单独做 DSL 存储版本转换：测试环境的 DSL 由同步从草稿得到）；`CreateSystemTables` 在系统表已存在时（续跑、测试环境重建）也执行这组语句，旧结构的测试环境在下次同步或重建时自愈。

## 15.5 备份与恢复

| 对象 | 方式 | 责任方 |
|---|---|---|
| 数据库 | 企业现有 PG 备份方案（推荐 pgBackRest：全量 + WAL 归档，支持时间点恢复） | 企业 DBA |
| 附件（本地） | 文件级备份 `files.local.dir`；与数据库备份时间对齐（先数据库后文件，文件按内容哈希寻址，多余文件无害） | 企业运维 |
| 附件（S3） | 开启桶版本控制 | 企业运维 |
| KEK | 离线保管，丢失后加密数据无法恢复 | 企业安全 |
| 单个应用 | `zeokeel app export`（逻辑导出） | 应用管理员 |
| compose 小规模部署（可选，ADR-298） | 叠加 `deploy/compose/docker-compose.backup.yaml`：备份 sidecar 复用 compose 的 `postgres` 镜像，每天 `BACKUP_AT` 执行 `deploy/compose/backup/backup.sh`——`pg_dumpall --globals-only`（角色）→ `pg_dump -Fc zeokeel`（平台库与全部应用数据同库）→ files 卷 → db-credentials 卷 → users 卷（助理工作区，不含 `sessions/`、`.staging`、`.bridge`），附 `MANIFEST` 与 `SHA256SUMS`，按 `BACKUP_RETENTION_DAYS` 清理；`users_dir/.disks/*.img`（image 模式）常驻挂载、在线复制只是崩溃一致，定时备份默认跳过并在 MANIFEST 记 `disks=skipped`，一致备份为低峰期停 zeokeel 后 `backup.sh --once --with-disks`，或 LVM/ZFS/btrfs 快照。恢复用同一叠加的 `restore` 服务（`restore.sh`，需 `--yes`，检测到活动连接时拒绝）；演练步骤 `docs/user/restore.md` | 企业运维 |

- 恢复演练：发布包中附带恢复手册（compose：`docs/user/restore.md`，停服务 → 恢复 PG → files → users/.disks → `zeokeel doctor --after-restore` → 验证）；`zeokeel doctor --after-restore` 检查附件引用完整性（`files` 中 `ready` 状态的文件在存储中都存在），以及助理工作区与磁盘镜像（检查项 `workspaces`「助理工作区与磁盘镜像完整」：数据库登记的用户工作区目录在 `runtime.users_dir` 下存在，image 模式下 `.disks/<user>.img` 存在；runtime 未启用时为 INFO 跳过；ADR-298）。KEK 不在任何备份内，必须离线另存。
- 大批量回填或清理后，可在低峰期整理表膨胀（PG 19 的 `REPACK`），`zeokeel doctor` 报告膨胀率超过 30% 的表。由 DBA 以 `zeokeel_migrator` 连接（psql，非连接池）执行：

  ```sql
  SET ROLE zeokeel_app_crm_owner;        -- 表的 owner 角色；平台表用 zeokeel_platform_owner
  REPACK (CONCURRENTLY) app_crm.opportunity;
  RESET ROLE;
  ```

  限制：
  - 需要表的 MAINTAIN 权限，因此以表的 owner 角色执行；
  - 表必须有主键（或基于索引的 replica identity）；平台创建的表都有主键；
  - 每个执行中的 `REPACK (CONCURRENTLY)` 占用一个复制槽，`max_repack_replication_slots` 默认 5，修改需重启 PG；槽用尽时报错；
  - **不能**在事务块中执行；
  - 不支持分区表（`platform.audit`、`platform.call_log`、`app_<key>_sys.audit`、`app_<key>_sys.record_history` 须逐个分区执行）和 UNLOGGED 表；
  - **非 MVCC 安全**：在 REPACK 之前取得快照的事务之后读取该表可能看到空表。因此不得在该应用有进行中的迁移、回填、导出或长事务时执行（执行前确认 `pg_stat_activity` 中没有早于开始时间的事务）。

## 15.6 日志

- `log/slog`，JSON 格式，输出到标准输出。
- 每条日志的公共字段：`time`、`level`、`msg`、`instance`、`trace_id`、`request_id`、`user_id`、`client_id`、`app`、`capability`。
- 禁止记录：密码、token、Cookie、KEK/DEK、请求和响应的完整 body、敏感字段值。
- 访问日志：每个 HTTP 请求一条（方法、路由模板而非原始路径、状态码、耗时、大小）。
- 取消不是故障（ADR-365）：上下文已被取消、或错误属性包裹了 `context.Canceled`（页面跳转、员工点停止）的 ERROR / WARN 日志由日志处理器统一降为 DEBUG；超时（`context.DeadlineExceeded`）照常记录。

## 15.7 指标（Prometheus）

| 指标 | 类型 | 标签 |
|---|---|---|
| `zeokeel_capability_calls_total` | counter | `app`、`verb_class`、`channel`、`outcome` |
| `zeokeel_capability_duration_seconds` | histogram | `app`、`verb_class`、`channel` |
| `zeokeel_http_requests_total` | counter | `route`、`status` |
| `zeokeel_http_request_duration_seconds` | histogram | `route`、`status` |
| `zeokeel_db_pool_acquired` | gauge | `pool` |
| `zeokeel_db_pool_idle` | gauge | `pool` |
| `zeokeel_db_pool_wait_seconds` | histogram | `pool` |
| `zeokeel_jobs_queued` | gauge | `queue` |
| `zeokeel_jobs_running` | gauge | `queue` |
| `zeokeel_jobs_failed_total` | counter | `queue` |
| `zeokeel_job_lag_seconds` | gauge | `queue`（最老的就绪任务的等待时间） |
| `zeokeel_outbox_pending` | gauge | `app` |
| `zeokeel_migration_running` | gauge | `app` |
| `zeokeel_migration_paused` | gauge | `app`（迁移因锁等待退避、回填暂停或等待人工处理而暂停时为 1） |
| `zeokeel_backfill_remaining_rows` | gauge | `app`、`object` |
| `zeokeel_snapshot_number` | gauge | `app` |
| `zeokeel_confirmations_pending` | gauge | |
| `zeokeel_auth_failures_total` | counter | `method` |
| `zeokeel_audit_dropped_total` | counter | （读审计因队列满、写入器已关闭或写入失败而丢弃的条数，第 10.8 节） |
| `zeokeel_sandbox_runtimes_active` | gauge | `state`：`creating` / `running` / `resetting` / `failed`（第 20.2 节；`failed` 只计近 15 分钟失败的，失败行永久保留用于审计） |
| `zeokeel_sandbox_exec_duration_seconds` | histogram | `outcome`：`ok` / `nonzero`（非零退出）/ `timeout` / `canceled` / `error`（第 20.3.12 节；参数错误不计） |
| `zeokeel_agent_tasks` | gauge | `state`：未结束的状态 `queued` / `running` / `waiting_user` / `waiting_approval` / `waiting_external` / `blocked`（第 20.3 节；`blocked` 没有自动到期，只计近 24 小时进入阻塞的） |
| `zeokeel_agent_turn_duration_seconds` | histogram | `outcome`：回合状态 `done` / `failed`，推进本身出错为 `error`；没有产生回合的推进不计 |
| `zeokeel_budget_rejections_total` | counter | `reason`（user_daily / user_month / dept / org / price_missing，其它归 other；第 20.5 节；只计量模式下不会出现） |
| `zeokeel_sandbox_egress_bytes_total` | counter | `direction`（out / in；第 20.2.6 节；按出网记录落库时累加） |

- 上表是指标名的完整清单，一律写全名，不使用缩写；命名遵循 Prometheus 约定（计数器以 `_total` 结尾，单位后缀用 `_seconds`，名词用单数修饰时如 `http_request_duration_seconds`）。`route` 为路由模板（如 `/api/call/{capability}`），不是原始路径；`pool` 取第 4.3 节的池名（`runtime`、`worker`、`migrator`）。

能力 ID 作为标签基数过高（50 个应用 × 200 个对象），因此**禁止**把能力 ID 或对象名作为指标标签，只用两个标签：

- `app`：应用 key；平台能力为 `platform`。
- `verb_class`：能力的 `Verb`（第 10.1.1 节）：`query` `get` `aggregate` `create` `update` `transition` `action` `assign` `delete` `restore` `history` `share`（含 `unshare`、`shares`）`bulk`（含全部 `bulk_*`）`import` `export`；平台能力与应用领域能力（`dsl.*`、`migration.*`、`approval.*` 等）取 `Kind`：`query` / `mutation` / `job`。
- `outcome`：`ok` 或第 10.5.1 节的错误 `code`。

按单个能力排查时使用日志与调用日志（`platform.call_log`）。

Agent / 计费 / 沙箱指标（ADR-248）：两个 gauge（`zeokeel_agent_tasks`、`zeokeel_sandbox_runtimes_active`）由每个实例每 30 秒读平台库得到，各实例数值相同，告警规则一律用 `max` 聚合；其余四个在发生处打点（预扣拒绝、回合结束、命令结束、出网记录落库），按实例累加，告警用 `sum`。直方图桶为 0.1–600 秒（模型回合与命令比 HTTP 请求慢得多）。

## 15.8 告警建议（随发布包提供 Prometheus 规则文件）

| 告警 | 条件 |
|---|---|
| 任务积压 | `zeokeel_job_lag_seconds > 300` 持续 10 分钟 |
| 任务失败 | 1 小时内 `failed` 增加 > 10 |
| outbox 积压 | `zeokeel_outbox_pending > 10000` |
| 迁移暂停 | 有应用的迁移处于 `paused` 超过 30 分钟 |
| 连接池等待 | P95 等待 > 100ms |
| 实例失联 | `platform.instance.last_seen` 超过 60 秒（由 `/readyz` 与外部探活结合） |
| 认证失败激增 | 5 分钟内 > 100 |
| Agent 任务阻塞激增 | `zeokeel_agent_tasks{state="blocked"}` > 20 持续 10 分钟（`ZeoKeelAgentTasksBlocked`），或 1 小时内新增 `blocked` > 50（`ZeoKeelAgentBlockedSurge`，按 gauge 的 `delta` 近似） |
| 预算拒绝激增 | 5 分钟内 `zeokeel_budget_rejections_total` 增加 > 20（`ZeoKeelBudgetRejectionSpike`） |
| 沙箱运行时失败 | `zeokeel_sandbox_runtimes_active{state="failed"}` > 0 持续 5 分钟（`ZeoKeelSandboxRuntimeFailed`） |

规则文件为 `deploy/prometheus/zeokeel-alerts.yaml`（Helm chart 中 `files/zeokeel-alerts.yaml` 为同内容副本），每条告警的 `description` 用业务语言写明去哪个页面处置。系统状态页（`/admin/system`，`platform.system.status` 的 `health` 段）同时给出"助理 / 用量与计费 / 运行环境"三张健康卡，口径与上述告警一致：助理卡在近 24 小时阻塞任务 > 20 时为"需要关注"；计费卡在开启拦截且缺组织预算或当前模型价目时为"需要关注"；运行环境卡在近 15 分钟有失败的会话运行时为"需要关注"，未启用时显示"未启用"及原因（ADR-248）。运行环境卡另显示「磁盘配额：硬限制 / 软限制」（`health.runtime.diskMode` / `diskReason`），软限制时附业务化说明与 `zeokeel runtime doctor` 处置提示，但不改变卡片状态（ADR-270）。

## 15.9 健康检查

| 端点 | 含义 |
|---|---|
| `/healthz` | 进程存活 |
| `/readyz` | 数据库可连接、快照已加载、未处于关闭中；失败时负载均衡摘除该实例 |

## 15.10 分区表维护

| 表 | 分区粒度 | 预建 | 过期删除 |
|---|---|---|---|
| `platform.audit` | 按月 | 未来 3 个月 | 超过审计保留天数（`platform.setting`，默认 365 天）的整月分区 `DROP` |
| `app_<key>_sys.audit` | 按月 | 未来 3 个月 | 同上 |
| `app_<key>_sys.record_history` | 按月 | 未来 3 个月 | 不自动删除 |
| `platform.call_log` | 按天 | 未来 7 天 | 超过 30 天的分区 `DROP` |
| `platform.sandbox_egress` | 按月 | 未来 3 个月（`zeokeel` 启动/升级时预建；迁移含 `default` 分区兜底） | 超过 180 天的分区 `DROP`（清理任务待实施；当前 `default` 分区承接未预建月份） |

- 所有分区表主键为 `PRIMARY KEY (id, at)`（分区键必须包含在唯一约束中）。
- 维护任务（第 11.6 节，每天 03:30，队列 `maintenance`）使用 **migrator 池**，在事务内以 `SET LOCAL ROLE` 切换到表的 owner 角色执行 DDL：平台表用 `zeokeel_platform_owner`，应用表用 `zeokeel_app_<key>_owner`。runtime 与 worker 池没有 DDL 权限，不得执行分区维护。
- 新建分区：`CREATE TABLE IF NOT EXISTS <表>_<yyyymm> PARTITION OF <表> FOR VALUES FROM (…) TO (…)`，使用 `lock_timeout = '200ms'`（需要短暂锁父表），失败时 1 分钟后重试，最多 10 次。新分区自动获得父表的分区索引；RLS 策略与授权不会继承到分区，分区一律只经父表访问，RLS 与授权在父表上生效，分区无需单独授权。
- 删除分区：先 `ALTER TABLE <表> DETACH PARTITION <分区> CONCURRENTLY`，再 `DROP TABLE <分区>`。`DETACH … CONCURRENTLY` 不能在事务块中执行，因此这一步不使用 `SET LOCAL`，而是在专用连接上 `SET ROLE` 执行后立即 `RESET ROLE` 并关闭该连接。
- 写入的 `at` 落在没有分区的范围时插入失败；为此没有 DEFAULT 分区，由预建窗口与 `zeokeel doctor` 检查（15.2.1）保证。

## 15.11 PostgreSQL 通知通道

实例之间通过 `LISTEN` / `NOTIFY` 协调。每个实例的 listen 连接（第 4.3 节）执行 `LISTEN zeokeel_events, zeokeel_jobs, zeokeel_outbox`。

| 通道 | 发送方 | 载荷 | 接收方动作 |
|---|---|---|---|
| `zeokeel_events` | 发布、迁移、角色与成员变更、设置变更、应用状态变更、认证吊销 | JSON，`type` 必填；消息类型、载荷与接收方动作的完整清单见第 4.3 节（`dsl_published`、`snapshot_changed`、`app_status`、`roles_changed`、`settings_changed`、`auth_revoked`、`cache_invalidate`） | 按第 4.3 节；快照变化时另调用 SDK 的 `NotifyToolListChanged`（第 10.10.1 节） |
| `zeokeel_jobs` | 任务入队 | 队列名，如 `workflow` | 唤醒该队列的消费者（第 11.1.2 节） |
| `zeokeel_outbox` | 业务事务写入 outbox | 应用 key | 唤醒 outbox 分发器（第 11.2 节） |

- `NOTIFY` 只是唤醒信号，不保证送达（listen 连接断开期间的通知会丢失）。每个接收方都必须有轮询兜底：任务队列每 1 秒，outbox 分发器每 1 秒，快照与角色缓存在 listen 连接重连后全量校验快照号。
- 载荷不超过 1000 字节（第 4.3 节），不包含业务数据。
- listen 连接断开时以 1 秒起、上限 30 秒的指数退避重连；断开超过 30 秒时 `/readyz` 失败。

## 15.12 性能测试运行手册（ADR-099）

1. **环境：** 验收用第 1.5 节的硬件（zeokeel 单实例 8 vCPU / 16 GB，PG 同规格独立部署）；其他硬件上的结果标注为 "本机基线"，记录 CPU、内存、PG 参数、数据规模与压测机是否同机。PG 启用 `pg_stat_statements`（`shared_preload_libraries`）。`server.trusted_proxies` 包含压测机地址（500 并发登录需要带 `X-Forwarded-For` 绕开按 IP 的登录限流，第 9.2.1 节）。
2. **造数：** `go run ./test/perf/datagen -apps 50 -users 5000 -rows 20000 -seed-dsn <超级用户 DSN> -mcp -ratelimit-read 100000 -ratelimit-write 100000 -out test/perf/results/manifest.json`（管理员密码经环境变量 `ZEOKEEL_PERF_ADMIN_PASSWORD`）。单表规模另用 `-apps 1 -key-prefix big -rows <行数>` 写入一个应用。
3. **驱动：** 有 k6 时 `test/perf/run.sh`；没有 k6 时 `go run ./test/perf/loadgen -scenario read|write|concurrent|mcp|snapshot -manifest … [-rate -duration -vus -max-vus -online -ramp -xff -query-pages]`，阈值不达标时退出码 99。场景、阈值与 `test/perf/k6/*.js` 相同；`startup` 用 `test/perf/startup.sh`。
4. **采集：** 每个场景记录 zeokeel 进程与 PG 容器的 CPU / 内存、`/metrics` 前后快照与 `pg_stat_statements` 前 20 条；应用进程的热点用 `go test -bench` 复现（服务端不开放 pprof 路由，第 10.12 节）。
5. **判定与入库：** `go run ./test/perf/perfresult check <结果 JSON…>`；有结果库时 `perfresult ingest -label <标签> -baseline <基线标签>` 与上一次比较。摘要（命令、环境、结果表、瓶颈与建议）写入 `docs/perf/<年-月>-<环境>.md`。

## 15.13 多环境发布（ADR-097）

开发、测试、正式各是一套独立部署（各自的 PG，ADR-013）。应用版本在部署之间按下面任一方式搬运，三者都只保存草稿、给出计划，发布仍走 `<app>.dsl.publish`（人工确认），不绕过迁移引擎，计划与风险对使用者可见：

1. **导出包：** 在来源部署 `zeokeel app export`（或 `platform.app.export`），在目标部署首次 `zeokeel app import`（新建，保留稳定 ID，含数据），之后每次 `zeokeel app import <文件> --into <key>`（升级导入，只搬 DSL，第 6.19.3 节）。
2. **Git 目录：** `zeokeel dsl export` 导出目录纳入版本库；CI 中 `zeokeel dsl validate` 离线校验，`zeokeel dsl apply --plan-only` 在测试部署预览，`zeokeel dsl apply --publish --max-risk medium` 发布（需要人工确认时退出码 3，CI 暂停等待审批后重跑）。首次推送用 `--write-ids` 把稳定 ID 写回文件并提交，保证各部署的稳定 ID 一致。
3. **回滚：** 构建工作室版本历史 "恢复到此版本"（`<app>.dsl.rollback`，第 6.21 节）；回滚是有计划、可审计的正向迁移，不是 "恢复数据库"。

平台设置 `deployment.env_label`（不超过 20 个字，例如 "测试环境"）与 `deployment.env_color`（`red`、`orange`、`gold`、`green`、`cyan`、`blue`、`purple`、`gray` 或 `#RRGGBB`）为可选项：设置后控制台顶栏与应用站点顶栏显示环境标识（`platform.deployment.info`，任何登录用户可读），防止在错误的环境中操作。灰度发布不支持。
