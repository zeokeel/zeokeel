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

# 用户隔离运行时（ADR-148、ADR-170、ADR-455；默认启用，无功能开关；宿主不支持时启动自检降级）。
# 规范键为顶层 runtime.*；兼容旧写法 security.runtime.*（两者同时出现时顶层非默认值优先；解析后统一归一化）。
runtime:
  enabled: true                                    # 默认启用；平台不提供关闭开关，宿主不满足前置时由启动自检自动降级
  uid_range: "100000-2147483647"                   # 映射到宿主的非特权 uid 区间；不含 0；默认 100000–2147483647，终点最大 2147483647（第 20.2.2 节，ADR-524）
  # 容器内由启动入口渲染（见 15.3.3）：
  # rootfs_dir: /run/zeokeel/sandbox               # /app/sandbox.img 只读 loop 挂载到 /run/zeokeel/sandbox/<sha256>
  # base_image: "<64 位小写 sha256>"             # entrypoint 写入当前 sandbox.img 的 sha256
  # users_dir: /var/lib/zeokeel/users
  # cgroup_root: /sys/fs/cgroup/zeokeel
  egress:
    mode: proxy                                    # 唯一取值：出网开放但经平台代理（第 20.2.6 节）
    network: auto                                  # auto（默认）：默认 Exec 接入 veth/nft 强制重定向（需 root+CAP_NET_ADMIN+宿主 ip/nft；不可用/失败自动回退环回+告警，doctor error/warn，不声称强制）；off：显式关闭重定向，仅 HTTP(S)_PROXY 注入
    flush_interval: 60s                            # 流量聚合落库间隔
    retention_days: 180                            # platform.sandbox_egress 保留天数（网络日志，小于 180 按 180 执行，ADR-525）
    # proxy_url: http://10.200.0.2:18080           # 可选全局代理：网络接入可用时被每会话 http://<网关>:<ProxyPort> 覆盖；回退/off 时用于注入 HTTP(S)_PROXY（仅 http/https、含主机、无凭据/查询串/片段/路径）；空=不注入
    # no_proxy: "127.0.0.1,localhost,::1"          # 可选：NO_PROXY/no_proxy；空=注入默认回环列表；禁控制字符/≤1024
    # subnet: 10.200.0.0/16                        # 会话网段（ADR-249）：IPv4，前缀 16–24，每会话一个 /30；同机多实例必须各用一段（如 10.201.0.0/16）
    # port_range: 20000-29999                      # 宿主代理端口池（ADR-249）：每会话占 2 个端口；同机多实例必须各用一段；zeokeel runtime doctor 的 egress-subnet 检查网段/端口占用
    # 宿主桥 socket 目录默认 <runtime.users_dir>/.bridge（≤100 字节；/run 只读环境不可用）（第 20.3.11 节）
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
  enabled: true                                  # 默认启用；模型参数在 platform.setting（第 14.2 节）
browser:
  extension_key_file: ""                         # 可选：浏览器插件签名私钥（PEM，RSA ≥ 2048 位，不进仓库）；配置后提供组策略用的 /browser/ext/update.xml 与签名 crx（第 21.10.1 节，ADR-475）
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
| 站点名称、通知渠道 `notify.channels`、审计保留天数 `audit.retention_days`（默认 365）、调用日志保留天数 `call_log.retention_days`（默认 180）、运行记录保留天数 `retention.records_days`（默认 180，0 或不少于 30，第 15.10.1 节）、`deployment_id` | `platform.setting` | `deployment_id` 由 `init` 生成，只读。`notify.channels` 为数组 `[{name, type: wecom\|dingtalk\|feishu, url, secret?, kinds?}]`：`name` 唯一（1–64 字符），`url` 为机器人 Webhook 的 http(s) 地址，`secret` 是钉钉、飞书的加签密钥（`dek_platform_secrets` 加密保存，`settings.get`、响应与审计中为 `"***"`；更新时传 `"***"` 表示沿用同名渠道已保存的密钥），`kinds` 为推送的通知类别（`approval`、`mention`、`automation`、`system`，省略为全部）。站内通知（`notify.deliver` 任务与 `platform.notification.send`）写入后，每条通知向匹配类别的渠道各推送一次（`notify.channel` 任务，经出站客户端，第 16.6 节）。保留天数类设置（`audit.retention_days`、`call_log.retention_days`、`agent.activity_retention_days`）只接受 0（永久保留）或不小于 180 的整数（网络日志留存不少于六个月，ADR-525，第 15.10 节） |
| API 组名 `dsl.api_group` | `platform.setting` | 由 `zeokeel init` 写入品牌固定值 `zeokeel.com`，只读（第 5.2.4 节） |
| 内置定时任务时区 `server.timezone` | 配置文件 | 第 11.6 节 |
| KEK `security.kek_file` / `security.kek_files` | 配置文件 | 第 4.4 节 |

- "配置文件给默认值，`platform.setting` 可覆盖" 的项：`platform.setting` 中没有该键时使用配置文件的值。

## 15.2 命令行

| 命令 | 说明 |
|---|---|
| `zeokeel serve` | 启动服务 |
| `zeokeel init` | 首次安装：用 `zeokeel_admin` 连接，创建登录角色与平台角色、schema、平台表、`system` 用户、`deployment_id`、API 组名 `dsl.api_group`（品牌固定值，第 5.2.4 节）、首个管理员（交互输入或 `--admin-username`、`--admin-password-file`），生成签名密钥。单 compose 下由启动入口在首次启动时自动执行（15.3.2）；CLI 保留用于本地开发/排障 |
| `zeokeel upgrade` | 平台库结构升级、应用系统表升级、DSL 存储版本转换（用 `zeokeel_admin` 连接；应用 schema 的操作经成员关系链 `zeokeel_admin` → `zeokeel_migrator` → 应用角色 `SET ROLE` 执行，15.4）；读取配置文件中的 `search.embedding`，配置了嵌入接口时为各应用执行 `semantic.EnsureTable`（第 13.3 节）；`--dry-run` 只打印将执行的变更 |
| `zeokeel doctor` | 检查项见 15.2.1 |
| `zeokeel runtime doctor` | 用户隔离运行时的环境自检（第 16.7 节、ADR-148）：内核支持 user namespace 与 cgroup v2、`/etc/subuid` 可映射、容器 capability 集合是否足够、sandbox.img 已只读 loop 挂载（`/run/zeokeel/sandbox/<sha256>`）、`/var/lib/zeokeel/users` 可写且属主正确。会短暂创建/清理探测目录（不是严格只读）；任一必需项失败时非零退出并给出处置建议。运行时默认启用；启动入口在启动时执行自检，失败时**自动降级并在启动日志与 `/admin/runtime` 显式提示原因**，不阻断其他功能 |
| `zeokeel runtime cgroup-setup` / `sandbox-mount`（隐藏内部命令） | 容器启动入口调用，不作为用户命令文档：`cgroup-setup` 在容器自己的 cgroup namespace 内创建委派子树 `/sys/fs/cgroup/zeokeel`（15.3.3）；`sandbox-mount` 把镜像内 `/app/sandbox.img` 只读 loop 挂载到 `/run/zeokeel/sandbox/<sha256>` 并输出 sha256。rootfs 不再由用户手工导入/列出 |
| `zeokeel connector import <tar>` / `list` | 离线导入连接器发布物（ADR-382，第 23.5.1.1 节）：校验 sha256 与每个包的 `connector.yaml`、二进制，整包通过才落盘到 `connectors.dir/<名称>/<版本>/` 并把 `current` 指向新版本；任何一个包不合法则整包拒绝、不改动现有连接器。已导入的版本跳过解压。`list` 列出各连接器及其版本并标出当前版本。不需要网络与数据库；`zeokeel runtime doctor` 含"connectors"检查 |
| `zeokeel runtime gc` | 回收无引用的用户运行时目录与过期快照（P1）：删除 `state = absent` 的 `upper/`，按 `platform.user_runtime.last_active_at` 清理超过配置保留期且 `workspace/` 已被用户确认删除的运行时；`--dry-run` 只打印将删除的路径 |
| `zeokeel version` | 版本、提交、构建时间、支持的 PG 范围、DSL 版本 |
| `zeokeel dsl validate <目录>` | 离线校验 DSL；接受任意组名（按第 5.2.4 节改写为 `zeokeel.com` 后校验）。输入为第 5.3.3 节的导出目录（递归读取 `*.yaml` / `*.yml`，按 kind 顺序拼接；Script 的 `sourceFile` 读入同目录的脚本文件）或单个多文档 YAML 文件；按全部功能（全部里程碑的 kind 与特性）校验，不连接数据库，因此不检查跨应用引用与其他应用的能力。逐条打印诊断 `<文件>:<行>:<列>: 错误 / 警告：…`，有错误时非零退出 |
| `zeokeel dsl convert --to <版本> <目录>` | 离线转换 DSL 版本（如 `--to v1`；组名保持不变，第 5.2.2 节） |
| `zeokeel dsl schema --out <目录>` | 导出各 kind 的 JSON Schema（不连接数据库）。文件名为 `<kind 小写>.schema.json` |
| `zeokeel dsl export <app> --out <目录>` | 导出应用当前发布版本的 DSL：每个资源一个 YAML 文件，内容为保存时的原始文本（`dsl_version.sources`，保留注释和键顺序），目录结构见第 5.3.3 节（`--out` 即该结构的根目录，必须不存在或为空；Script 的 `source` 另存为 `scripts/<name>.js`）。使用 `database.migrator_url` 连接，以应用 migrator 角色在只读事务中读取 |
| `zeokeel dsl apply <目录> --server <URL> --app <key> [--token-file <文件>] [--plan-only] [--publish] [--max-risk medium] [--write-ids] [--create --name <名称>]` | 经开放 API 把 Git 目录中的 DSL 推送到某个部署的应用（ADR-097，第 15.13 节）：读取目录（与 `dsl validate` 同一读取函数）→ 读取服务端基线（草稿，没有时为发布版本）→ `<app>.dsl.draft.validate`（候选：每个文件一项 `sources`，基线中目录里没有的资源列入 `remove`）→ `draft.save`（按资源保存，`ifContentHash` 为基线哈希；缺少的稳定 ID 沿用基线或新分配）→ `draft.plan`，打印摘要、风险与计划。`--publish` 且计划可执行、风险不超过 `--max-risk`（`low`/`medium`/`high`/`critical`，默认 `medium`）时调用 `dsl.publish {contentHash}`；风险超过时非零退出（草稿保留）。发布需要人工确认（428）时打印 `confirmUrl`，以**退出码 3** 结束。`--write-ids` 把服务端草稿中的稳定 ID 写回目录中的文件（只补缺少的 ID，保留注释与键顺序）。`--create` 应用不存在时以目录内容组成 v1 导出包调用 `platform.app.import` 新建（保留目录中的稳定 ID；需要平台管理员令牌），等待应用就绪后照常生成计划。令牌取自 `--token-file`（去掉首尾空白），否则取环境变量 `ZK_TOKEN`——它是 CLI 的运行参数，不是配置项，因此不用 `ZEOKEEL_` 前缀（15.1.1）。令牌需要 `app:<key>:admin` scope（第 8.2 节）；API 令牌属于外部通道，应用的 MCP 接入阶段（第 10.9.3 节）须为 `write_confirm` 或 `write`，只读阶段下保存草稿返回 `forbidden` |
| `zeokeel app export <key> --out <文件>` | 导出应用：DSL + 数据 + 附件，生成 `.zeokeel.tar.zst`（v2，`internal/schema/bundle`）：zstd 压缩的 tar，条目依次为 `manifest.json`（`{format: "zeokeel.app-bundle/v2", app: {key, name}, apiGroup, versionNo, exportedAt, entries}`，`entries` 按出现顺序列出其余条目的路径、类型、长度、SHA-256 与行数）、`dsl.yaml`（当前发布版本保存时的原始多文档 YAML，含稳定 ID）、`files.jsonl`（就绪附件的元数据与记录关联）、`blobs/<sha256>`（附件内容，按哈希去重）、`tables/NNN-<对象 ID>.jsonl`（每对象一张表，按引用拓扑排序；每行一条记录：保留记录 ID 与系统列，加密字段为明文、不含盲索引列）、`m2m/NNN-<对象 ID>-<字段 ID>.jsonl`、`counter-NNN.jsonl`（编号计数器）。数据在应用 migrator 角色的一个 `REPEATABLE READ, READ ONLY` 事务中以 `COPY (…) TO STDOUT (FORMAT json)` 读取（SQL 由 data 模块生成）。CLI 以 `system` 用户执行 `platform.app.export`，等待导出任务完成（由运行中的 `zeokeel serve` 的 worker 执行），再按任务结果的 `sha256` 从附件存储复制文件到 `--out` 并校验；未启用附件存储时写出 v1 兼容包。v1 兼容包为 UTF-8 JSON 文本 `{format: "zeokeel.app-bundle/v1", app: {key, name}, apiGroup, versionNo, exportedAt, dsl}`，只含 DSL |
| `zeokeel app import <文件> --admin <用户名> [--key <新 key>]`；`zeokeel app import <文件> --into <key> --admin <用户名> [--replace-draft]` | 导入应用；DSL 的组名改写为 `zeokeel.com`（第 5.2.4 节）。能力 `platform.app.import` 校验导出包（格式标识、DSL 可解析、恰有一个 Application），把组名与应用 key 改写后作为初始 DSL 入队建库任务（6.19.1，首次发布即导入的 DSL）；无效导出包同步返回 `validation_failed`。v2 导出包另在同一事务中入队 `app.import_data`：应用仍为 `provisioning` 时每 3 秒重试（不计失败次数），建库任务失败则放弃；应用可用后逐条目导入——附件写入新应用的存储与 `files` / `file_link`，业务表要求为空，记录 ID 与系统列保留，加密字段用新应用 DEK 重新加密并重算盲索引，本部署不存在的用户（创建人、负责人、用户字段等）映射为 `system`，尚未导入或自引用的可空引用先置空、全部导入后回填，计数器取较大值；结果为 `{tables, rows, files}`；完成后入队 `app.search_reindex`（队列 `backfill`），逐条执行与 `search.index` 相同的重建（全文索引，语义检索开启时同步向量），结果 `{records}`。CLI 读取导出包：v1 以 `content` 执行同一能力；v2 以其中的 DSL 组成 v1 兼容包执行能力（同样的校验、改写与平台审计），把导出包暂存到新应用的附件存储并入队同一个 `app.import_data`（与能力共用导入函数，完成后删除暂存对象）。CLI 必须用 `--admin` 指定一个已存在的用户（用户名不区分大小写），以其身份执行能力，建库任务把该用户绑定为新应用的 `rol_admin`；未指定时报错拒绝，避免导入出没人能访问的应用（能力调用时发起人即为管理员）；`--key` 省略时使用导出包中的应用 key。任务由运行中的 `zeokeel serve`（含 worker 角色）执行，CLI 打印任务 ID 后返回、不等待。未导出：记录历史、评论、审批与流程实例、部门关联。**`--into`（升级导入，ADR-097）：** 以 `--admin` 用户执行 `platform.app.import {targetApp, content, replaceDraft?}`（第 6.19.3 节；v2 导出包只取 DSL），把导出包的 DSL 存为已有应用的草稿并打印诊断或迁移计划与回收站保留天数；不导入数据、不发布，不能与 `--key` 同时使用 |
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
| `platform.setting` 中的 `dsl.api_group` 等于当前二进制的品牌 `apiGroup`（第 5.2.4 节），且 `platform.data_key` 中存在 `dek_platform_hmac` 与 `dek_platform_secrets`（第 4.4 节） | 错误 |
| 未配置独立文件域名 `files.public_url`（附件使用同源 `/files/*`，第 13.1.5 节） | 提示 |
| PG 19 升级提示：`pg_database.datlocprovider` 不是 libc（`c`）且平台库记录的上次 PG 大版本 < 19 时，提示重建 `search_doc`（第 2.1.1 节） | 警告 |
| 分区维护：分区表未来 3 个月的分区存在（15.10） | 警告 |
| 表膨胀率 > 30% 的表（15.5） | 提示 |
| PG 参数建议（`pg_tuning`，ADR-538）：`jit = on`、`random_page_cost ≥ 2`、`shared_preload_libraries` 未含 `pg_stat_statements`（无权读取时不报）、`shared_buffers ≥ 8 GiB` 而大页未启用（`huge_pages_status = off`），按 15.3.4 给出建议 | 提示 |
| 应用负责人卫生（`app_owner_hygiene`，ADR-227）：列出负责人（`rol_admin`）超过 3 人、经用户组或部门授予负责人、或没有负责人的 `active` 应用，建议改用应用开发者 / 业务管理员或由平台管理员 "接管应用" | 警告（逐个应用列出原因） |
| 平台审计哈希链（第 10.8.1 节，M5）：校验末尾 10000 条；未启用（迁移 0004 未执行）时提示，有未入链的记录时警告 | 错误 |
| `--after-restore`：`active`、`disabled` 应用的 `files` 中 `ready` 状态的文件在当前 `files.backend` 存储中都存在（15.5） | 错误（逐个文件列出） |
| `--after-restore`：`platform.user_runtime` 登记过的每个用户在 `runtime.users_dir` 下有工作区目录或磁盘镜像 `.disks/<user>.img`（检查项 `workspaces`，ADR-298）；`users_dir` 不存在为错误，个别用户缺失为警告并逐个列出（可能已按保留期回收）；运行时不可用时为提示 | 错误 / 警告 |
| 沙箱基础镜像存在（`sandbox_rootfs`，ADR-474）：启用用户隔离运行时时，`runtime.rootfs_dir` 下 `runtime.base_image`（未配置时自动发现的唯一 sha256 目录）存在且非空；未启用时为提示 | 错误 |
| 磁盘剩余空间（`disk_space`，ADR-474）：数据目录、本地附件目录、助理工作区目录（`runtime.users_dir`）所在文件系统剩余低于 10% 或 5 GiB；同一路径只查一次，不存在的目录跳过 | 警告（逐个目录列出） |
| 任务队列健康（`queue_health`，ADR-474）：近 24 小时有最终失败的任务（按 kind 列出前 5 个）、最老的到期排队任务等待超过 10 分钟、知识库整理 / 离职交接的业务行与任务对账不一致（`job_row_reconcile` 每 10 分钟修正） | 警告 |
| 用户隔离运行时前置（默认启用，等价于 `zeokeel runtime doctor`，第 16.7 节）：user namespace 可用、cgroup v2 已挂载且委派可写、`/etc/subuid` 与 `/etc/subgid` 含配置区间、sandbox.img 已只读 loop 挂载、`/var/lib/zeokeel/users` 可写 | 错误（列出缺项；失败时启动自检会自动降级沙箱） |

## 15.3 安装

### 15.3.1 部署形态

v1.0.0 唯一交付形态是**单 compose 三服务**（ADR-454）：Release 只发布 `docker-compose.yaml` 一个文件；镜像从仓库拉取并在 compose 内固定版本。

| 服务 | 镜像 | 说明 |
|---|---|---|
| `db` | `postgres:19.0`（Docker Hub 官方） | 只连 internal 网络，不发布宿主端口；initdb 内联在 compose configs 中，首次创建 `zeokeel_admin` 与 `zeokeel` 库 |
| `zeokeel` | `ghcr.io/zeokeel/zeokeel:v1.0.1`（GHCR 公开，linux/amd64） | 本体二进制、入口脚本、`/app/sandbox.img`、iproute2/nftables/e2fsprogs/curl/openssl；root+最小 caps、只读根、cgroup private；connect edge + internal；不发布宿主端口 |
| `caddy` | `caddy:2.11.9-alpine`（Docker Hub 官方） | 唯一对外入口，发布 80/443；compose 内联 Caddyfile（ADR-521）：主地址块 `{$SITE_URL}`（取 `x-site-url`，https 域名自动证书）与兜底块 `http://`（任意其他主机经 :80 反代），都 `reverse_proxy zeokeel:8080`；`trusted_proxies static private_ranges 100.64.0.0/10`（信任本机与内网前置代理的转发头）；证书/状态在 `./data/caddy` |

- 数据全在 compose 同目录 `./data/{pgdata,secrets,files,users,connectors,caddy}`；rootfs 不在宿主机（见 15.3.3）。
- 不使用 `.env`、外部配置文件、额外编排文件、功能开关或独立初始化/升级服务；配置值直接在 compose 内（`x-site-url`、数据库占位口令、`ADMIN_USERNAME`、`TZ` 等）。
- Release 只发布 compose；镜像 tar、二进制包、旧编排产物等不再发布（ADR-454）；完全离线环境需自行同步三个镜像到内网 registry（或镜像加速）。多实例/多宿主共享工作区不属于本版单 compose 交付。
- v1.0.0 只构建与发布 `linux/amd64`（ADR-453）。

### 15.3.2 首次安装步骤

1. 从对应版本 Release 下载 `docker-compose.yaml`（唯一附件），放在一个本地 ext4/xfs 目录。
2. 首次启动前按需编辑 compose 内固定值：`x-site-url`（默认 `http://localhost`；正式环境 `https://域名`，Caddy 自动 HTTPS）、`x-db-admin-password` / `POSTGRES_PASSWORD`（固定占位，仅 compose 内网可达，正式部署前建议修改）、`ADMIN_USERNAME`、可选 `ADMIN_PASSWORD`（不填则随机生成）、`TZ`。
3. 启动：

   ```bash
   docker compose up -d
   ```

4. 启动入口自动完成（不需要人工执行 `init`/`upgrade`/`doctor`/`serve`）：
   1. `cgroup-setup`：在容器自己的 cgroup namespace 内创建委派子树 `/sys/fs/cgroup/zeokeel`（见 15.3.3）；
   2. `sandbox-mount`：把镜像内 `/app/sandbox.img` 只读 loop 挂载到 `/run/zeokeel/sandbox/<sha256>`，并写入 `runtime.base_image`；
   3. 生成/加载密钥与配置：`/var/lib/zeokeel/secrets`（KEK 0600、`db_admin_password`、随机/指定的初始管理员密码、`.initialized`），渲染 `/run/zeokeel/zeokeel.yaml`（数据库指向 `db`、`public_url`、`trusted_proxies`、`assistant.enabled=true`、`runtime.enabled=true`、`rootfs_dir=/run/zeokeel/sandbox`、`users_dir=/var/lib/zeokeel/users`、`cgroup_root=/sys/fs/cgroup/zeokeel`、egress auto）；
   4. `runtime doctor` 自检：通过则日志记录；失败时打印详情并继续启动，沙箱自动降级；
   5. 首次（`.initialized` 不存在）执行 `zeokeel init`，随后写 `.initialized`，并打印"ZeoKeel 初始化完成"、访问地址、管理员账号与初始密码（同时落盘 `./data/secrets/platform_admin_password`）；
   6. 每次启动执行 `zeokeel upgrade`；
   7. `exec zeokeel serve`（API + worker + runtime 同进程）；`/readyz` 健康后 Caddy 启动。
5. 管理员用 `admin` 与初始密码登录 `x-site-url`，首次登录后修改密码；在 "平台管理 → AI 模型" 配置模型后可使用助手/沙箱任务。
6. 访问 `http://<host>/readyz`（经 Caddy）或容器内 `127.0.0.1:8080/readyz` 检查；沙箱自检在容器运行中用 `docker compose exec zeokeel zeokeel runtime doctor`（能力探测）与 `docker compose exec zeokeel zeokeel runtime selftest`（真实沙箱执行 `python3 --version && node --version`，输出 Python 3 / v26 两行；不依赖模型/数据库）。容器内 `zeokeel` 可用，`/etc/zeokeel/zeokeel.yaml` 指向 `/run/zeokeel/zeokeel.yaml`。

`zeokeel init` 事务语义（自动执行，不需要人工操作；以 `zeokeel_admin` 连接，失败整体回滚）：

1. 检查同集群单部署：存在 `zeokeel_migrator`、`zeokeel_runtime` 或任何 `zeokeel_platform_*` / `zeokeel_app_*` 角色时拒绝执行（ADR-013）。
2. `REVOKE ALL ON SCHEMA public FROM PUBLIC`。
3. 创建 `zeokeel_migrator`（LOGIN、CREATEROLE、BYPASSRLS）并 `GRANT CREATE ON DATABASE zeokeel TO zeokeel_migrator`、`GRANT pg_read_all_stats TO zeokeel_migrator`、`GRANT zeokeel_migrator TO zeokeel_admin WITH INHERIT FALSE, SET TRUE`（`upgrade` 经由它到达应用角色，15.4）；创建 `zeokeel_runtime`（LOGIN，无其他属性）。密码随机生成，以 SCRAM 方式设置。
4. 创建平台功能角色 `zeokeel_platform_owner`、`zeokeel_platform_rw`（NOLOGIN）；`GRANT zeokeel_platform_owner TO zeokeel_admin, zeokeel_migrator WITH INHERIT FALSE, SET TRUE`；`GRANT zeokeel_platform_rw TO zeokeel_runtime WITH INHERIT FALSE, SET TRUE`（第 4.2 节）。
5. 创建 schema `platform`（属主 `zeokeel_platform_owner`），以 `zeokeel_platform_owner` 执行平台库迁移，按第 4.5 节授权给 `zeokeel_platform_rw`。
6. 写入种子数据：`system` 用户（固定 ID `00000000-0000-7000-8000-000000000001`，`is_service = true`，不能登录）、`platform.setting` 的 `deployment_id`（ULID）与 `dsl.api_group`、首个平台管理员、DEK `dek_platform_hmac` 与 `dek_platform_secrets`（第 4.4 节）、首个令牌签名密钥（第 9.3.5 节）、`pg.last_major_version`（见 15.4）。
7. 生成 `zeokeel_migrator`、`zeokeel_runtime` 的随机密码并写入 `/var/lib/zeokeel/secrets/{migrator_pw,runtime_pw}`（只显示一次；密码文件权限 0600）。
8. 应用的功能角色不在 `init` 中创建：创建应用时由 `zeokeel_migrator` 创建并授予成员关系（第 6.19 节）。

反代由 Caddy 服务完成：主地址按 `x-site-url` 自动 HTTP/HTTPS，其他任意主机经 :80 纯 HTTP（ADR-521），转发 `X-Forwarded-For`、`X-Forwarded-Proto`、`Host`；`trusted_proxies` 覆盖 Docker 网络段；主域名外如有独立文件域名不在单 compose 默认配置中暴露。

### 15.3.3 用户隔离运行时的安装前置（默认启用，无功能开关）

用户隔离运行时（第 20.2 节）在镜像内默认启用（`assistant`、`runtime` 默认开启），不再提供功能开关环境变量。部署形态固定为 15.3.1 的单 compose；宿主不满足下列任一项时，启动自检失败、沙箱自动降级并打印原因，其余功能继续。

| 前置 | 要求 |
|---|---|
| 宿主操作系统 | Linux amd64。**不支持** Windows 容器、macOS Docker Desktop、无 `SYS_ADMIN` 的强化容器；此时助理退回「只对话 + 调能力」模式，不报错退出 |
| 镜像与编排 | 唯一本体镜像 `ghcr.io/zeokeel/zeokeel:v1.0.1`（root、iproute2/nftables/e2fsprogs、`/app/sandbox.img`、`/etc/subuid`）；唯一 compose 已设置 root、`cap_add: [SYS_ADMIN, MKNOD, SETUID, SETGID, CHOWN, DAC_OVERRIDE, FOWNER, FSETID, KILL, NET_ADMIN, SYS_RESOURCE]`、`seccomp=unconfined`、`apparmor=unconfined`、`cgroup: private`、`read_only: true`、tmpfs `/tmp`/`/run`、`device_cgroup_rules: ['b 7:* rmw', 'c 10:237 rmw']`；compose 不映射 `/dev/loop-control` 设备节点，启动代码在节点缺失时自行 `mknod c 10:237`。**禁止 `--privileged`**（第 16.7 节）；只有唯一本体镜像与唯一 compose 编排 |
| cgroup 初始化 | compose 使用 `cgroup: private`，不挂载宿主 `/sys/fs/cgroup`（ADR-457）。启动代码把容器自己的 `/sys/fs/cgroup` 重新挂成可写 cgroup2，把容器内现有进程迁入叶子 `/sys/fs/cgroup/init`，在根启用 `cpu`/`memory`/`pids`，再创建 `/sys/fs/cgroup/zeokeel` 委派子树；沙箱 cgroup 嵌套在容器 cgroup 下，受容器资源限制约束，容器内看不到宿主 cgroup 树。cgroup v2 不允许有进程的节点给子节点启用控制器，所以必须先迁入 `init`。每次启动幂等；没有独立的初始化服务 |
| 内核能力 | user namespace（`/proc/sys/user/max_user_namespaces` > 0）、cgroup v2 已挂载且可委派、`/etc/subuid` 与 `/etc/subgid` 覆盖配置的 `runtime.uid_range`（镜像内置 `root:100000:2147383648`，默认 `100000–2147483647`；平台以 root 直接写 `uid_map`，不覆盖时 doctor 只告警，ADR-524）；当前实现通过 userns 单映射 `0→host_uid` + workspace 递归 `Lchown` 切换属主（同用户并发会话需串行化） |
| 卷与数据盘 | `./data/users` 挂为 `/var/lib/zeokeel/users`（根文件系统仍 `read_only: true`），属于用户数据并纳入备份；`./data` 必须在本地 ext4/xfs，不能是 NFS/tmpfs；rootfs **不**落宿主机、不在宿主机保留 rootfs 目录；数据盘容量按 15.3.5 估算，workspace 不随重置清空 |
| rootfs 镜像 | 镜像内置 `/app/sandbox.img`（SquashFS + zstd 单层只读镜像；Node 26.15、Python 3/pip/uv、pnpm/yarn、pandoc、OfficeCLI、LibreOffice headless、tesseract OCR 与办公软件、OfficeCLI 官方技能、`zeokeel-call`，来源见 `deploy/rootfs/sources.lock` 与 `pip-requirements.txt`）；由 CMake 目标 `sandbox-image`（`deploy/rootfs/build-rootfs.sh --format img`）构建；启动代码只读 loop 挂载到容器内 `/run/zeokeel/sandbox/<sha256>` 作为 overlay lowerdir。**不落宿主机、不解压碎文件、没有手工导入/列出 rootfs 的步骤**；改动 rootfs 需要重建并发布本体镜像。宿主缺少 loop 模块/容器无 loop 设备权限时 rootfs 无法挂载：容器仍可创建，启动代码告警、沙箱自动降级；需宿主加载 loop 模块（`modprobe loop`）后重启容器（ADR-558） |
| 磁盘硬限制 | 镜像带 e2fsprogs（`mkfs.ext4`/`resize2fs`/`e2fsck`）；compose 放行 `b 7:*`、`c 10:237`，启动代码在 `/dev/loop-control` 缺失时自行 `mknod`（compose 不映射设备节点）。`runtime.disk.mode: auto`：loop 可用时每用户稀疏 ext4 镜像（`users/.disks/<用户>.img`，硬限制，`df` 显示配额）；不可用时退回 `measure` 软限制并告警；`./data` 不能在多宿主间共享 |
| 出网 | `runtime.egress.network: auto`：容器有 `NET_ADMIN` 与 `ip`/`nft`，每会话 veth + nftables 透明代理；失败自动回退环回代理并写 `Warnings`，不声称强制出网。只有 `NetworkProbe` 通过、doctor `egress-network=ok` 且执行结果无回退告警时，才可声称该次执行强制经代理 |
| 自检 | 启动入口在每次启动时执行 `zeokeel runtime doctor`；失败时打印详情并继续，沙箱自动降级、其余功能继续，`/admin/runtime` 显示失败原因。`doctor` 复用 `sandbox.Probe`（会短暂创建/清理临时目录、staging 挂载与 cgroup 探测目录，不是严格只读）；`egress-network` 实际校验，缺 `CAP_NET_ADMIN`/`ip`/`nft` → ERROR；`disk` 报告 `image`/`measure` 模式与原因 |
| 资源视图与磁盘镜像 | 沙箱内 `free`/`nproc`/`df` 显示分配给本次执行的内存、CPU 与磁盘配额（第 20.2.2 节，ADR-268/269）。`image` 模式镜像在 `users_dir/.disks/`，属于用户数据，按 `users_dir` 一并备份；服务进程常驻挂载时在线复制只是崩溃一致，备份按 15.5 停服后复制或文件系统快照。系统状态页「运行环境」卡显示硬限制/软限制 |
| 出网代理 | 仅在 `egress.network=auto` 实际成功时出网完全开放且强制经平台代理（第 20.2.6 节），无需客户配置白名单；代理随 `serve` 启动，无独立对外端口；未满足前置时回退环回代理并告警，不对外承诺强制代理 |
| 计费前置 | 默认只计量不拦截（`billing.enforce=false`，ADR-196）；开启拦截前设置组织预算与模型价目，账期按平台时区自然月在预扣时自动开通。`zeokeel doctor` 的「用量与计费前置」检查报告缺失项 |
| 计费对账告警 | 生产监控消费 `platform.audit` 中 `capability_id = 'platform.billing.settle' AND outcome = 'error'` 的记录进行告警/对账（第 20.5.6 节） |
| 流量记录存储 | `platform.sandbox_egress` 保留 180 天按月分区，随 `zeokeel upgrade` 的既有分区维护预建；纳入第 15.5 节备份对象 |

**交付与运维（ADR-454、ADR-455）**：

| 项 | 说明 |
|---|---|
| 镜像 | 唯一 `ghcr.io/zeokeel/zeokeel:v1.0.1`（含本体、入口、sandbox.img、ip/nft/e2fsprogs）；`postgres:19.0` 与 `caddy:2.11.9-alpine` 为官方镜像；Release 只附 compose，不附镜像 tar |
| 编排 | 唯一 `deploy/compose/docker-compose.yaml`：`db`、`zeokeel`、`caddy` 三服务；`zeokeel` 只读根、root + 上述 caps、`cgroup: private`、`./data/*` 卷；`caddy` 是唯一发布端口；无 `.env`、无 overlay、无额外配置文件 |
| doctor 项 | `image`（非 root 报错）、`apparmor`（AppArmor 拦截挂载）、`users-traverse`（users 父目录可穿越）、`rootfs`/`base-image`/`base-image-tools`（sandbox.img 已挂载且含 bash/python3/node/zeokeel-call）、`cgroup`（委派可写）、`disk`、`egress*` 等 |
| 定时维护 | `zeokeel serve` 启动时与每 5 分钟：到期运行时回收、`RuntimeGC`（含出网记录保留期）、清理崩溃遗留执行目录/暂存挂载/空 cgroup（> 1 小时）、刷新磁盘占用；结果写日志，无需外部 cron |
| 资源限额 | CPU、内存、工作区空间由管理员在 `/admin/runtime` 设置全局默认，并可为单个员工单独设置；会话临时空间只有全局值（第 20.2.7 节，ADR-462）。磁盘由平台强制（硬限制用每人工作区镜像 + 每会话临时镜像；软限制用测量 + 拒绝）；员工在助理界面查看用量（`platform.runtime.mine`），管理员在 `/admin/runtime` 查看每个运行时的已用/上限 |
| 出网拦截 | 沙箱不能访问宿主环回、宿主网卡地址、云元数据、其它沙箱网关、平台数据库与监听地址（20.2.6.x）；其余内网照常可达 |
| 上线验收 | 正式对试点员工开放前由**非作者验收人**按 `docs/user/sandbox-acceptance.md` 在目标 compose 环境执行：宿主/容器隔离检查、`runtime doctor`（能力探测）+ `runtime selftest`（真实执行 `python3 --version && node --version`，输出 Python 3 / v26）、助理对话中的办公软件/`zeokeel-call`/工作区验证、逃逸负向抽查、重启/升级/备份演练并签字。`runtime doctor` 通过不能单独判定沙箱可用；旧验收脚本与其他编排路径已删除 |
| CI | CI 的沙箱 job 在具备 Linux root/userns/cgroup v2/loop 的 runner 上运行真实沙箱集成与 `runtime doctor`；发布用 rootfs 由 CMake 目标 `sandbox-image`（`build-rootfs.sh --format img`，SquashFS + zstd）构建，夜间/手动测试用 rootfs 目录打包由 CMake 目标 `sandbox-rootfs-tar` 构建；CI 不能替代上一行的部署验收 |

### 15.3.4 PostgreSQL 参数建议（ADR-538）

本项目的负载是大量短事务（每个请求 2–3 个事务、每个事务几条按索引的语句）与少量按分区的批处理。下列参数随 `deploy/compose/docker-compose.yaml` 与性能测试环境（`test/perf/init.sh`）一起设置；自建数据库时按同样的值设置，`zeokeel doctor` 的 `pg_tuning` 检查给出提示：

| 参数 | 建议值 | 原因 |
|---|---|---|
| `jit` | `off` | 短查询的 JIT 编译开销大于收益，大查询（报表、导出）也很少达到收益阈值 |
| `random_page_cost` | `1.1`（SSD / 云盘） | 默认值 4 按机械盘估算，规划器会高估索引扫描、偏向顺序扫描 |
| `shared_preload_libraries` | 含 `pg_stat_statements` | 性能排查与本机基线（15.12）按语句统计 |
| `shared_buffers` | 主机内存的 25% | 数据库独占主机时；与 zeokeel 同机时酌减 |
| `effective_cache_size` | 主机内存的 50%–75% | 规划器估算可用缓存 |
| `huge_pages` | `shared_buffers ≥ 8 GiB` 时 `on`，并按 `shared_buffers` 配置 `vm.nr_hugepages` | 减少页表开销；大页不足时 `on` 会导致启动失败，`try` 则静默退回 |
| `max_connections` | ≥ 全部实例连接池之和 ÷ 70%（15.2.1 连接数预算） | |

- 分区表的统计：autovacuum 只分析各分区，不分析分区表的父表（PG 文档 "Updating Planner Statistics"），跨分区查询的行数估计会失真。每日分区维护最后对平台与各应用系统 schema 中的全部分区表执行 `ANALYZE (SKIP_LOCKED) ONLY <父表>`（15.10），不需要另行设置。
- 哈希分区的 32 个分区各自由 autovacuum 处理，阈值按分区大小计算，默认参数即可；不要对分区单独关闭 autovacuum。

**降级与回退**：单 compose 没有关闭沙箱的功能开关。宿主不支持时启动自检自动降级，沙箱不再可用但其他功能继续；`/var/lib/zeokeel/users` 保留不删（`zeokeel runtime gc` 另行回收），已产生的任务卡转为 `blocked` 并提示用户，不丢数据。版本回退通过备份 `./data` 后使用旧版本 compose 与镜像；跨大版本不支持直接回退。

### 15.3.5 版本要求与推荐配置（ADR-547）

单 compose 部署（15.3.1）把平台、数据库与助理电脑放在同一台机器上。

| 项目 | 最低 | 推荐 | 说明 |
|---|---|---|---|
| CPU 架构 | x86_64（amd64） | — | 镜像只发布 linux/amd64 |
| Linux 内核 | 5.11 | 6.1 及以上 | 沙箱在 user namespace 里挂 overlay 需要 5.11 起的 `userxattr`；loop 磁盘镜像用的 `LOOP_CONFIGURE` 需要 5.8；5.14 起有 `cgroup.kill`（更早的内核逐个结束进程）。CentOS 7、RHEL 8 等 5.11 以下的内核不能运行沙箱 |
| cgroup | v2（统一层级） | — | `stat -fc %T /sys/fs/cgroup` 输出 `cgroup2fs` |
| Docker Engine | 20.10 | 最新稳定版 | 20.10 起支持容器私有 cgroup namespace（compose 的 `cgroup: private`） |
| Docker Compose | v2.23.1 | 最新 v2 | compose 文件用内联 `configs.content` 提供初始化脚本与 Caddyfile，v2.23.1 起支持 |
| 发行版 | — | Ubuntu 22.04 / 24.04 LTS、Debian 12 / 13 | 满足上面内核与 cgroup 要求的其他发行版也可以。已实测：Ubuntu 24.04（内核 6.8）、Debian 13（内核 6.12），Docker 29 |
| 硬盘 | 本地 ext4 / xfs | SSD 或 NVMe | 不能放在 NFS、tmpfs 上 |

按员工数的推荐配置：

| 档位 | CPU | 内存 | 硬盘 | 默认同时执行的助理任务 | 一般使用的员工数（高峰约 12% 同时在办） | 重度使用的员工数（高峰约 1/3 同时在办） |
|---|---|---|---|---|---|---|
| 体验 | 4 核 | 4 GB | 200 GB | 约 3 个 | 25 人以内 | 10 人以内 |
| 小团队 | 4 核 | 8 GB | 250 GB | 约 6 个 | 50 人以内 | 20 人以内 |
| 部门 | 8 核 | 16 GB | 500 GB | 约 12 个 | 100 人以内 | 35 人以内 |
| 小型企业 | 16 核 | 32 GB | 1 TB | 约 25 个 | 200 人以内 | 75 人以内 |
| 中型企业 | 32 核 | 64 GB | 2 TB | 约 50 个 | 400 人以内 | 150 人以内 |
| 大型企业 | 64 核 | 128 GB | 4 TB | 约 100 个 | 850 人以内 | 300 人以内 |

- **同时执行数**：默认取本机可用内存（GB）× 80%，即每个任务按单个助理电脑的内存上限 1 GB 计（管理员可在 "运行环境 → 资源限额" 调整）。超出的任务排队，对话优先，不会报错，只是要等。
- **员工数怎么估的**：按 "当天用助理的人数比例 × 每人每天的任务数 × 每个任务的执行时长 ÷ 8 小时 × 高峰系数" 估算高峰时同时在办的比例。一般使用取 60% × 12 个 × 4 分钟 ÷ 8 小时 × 2，约 12%；重度使用（助理是每个人的主要工作入口，或大量定时任务在上班时同时触发）取 85% × 20 个 × 8 分钟 ÷ 8 小时 × 1.2，约 1/3。只用业务应用、不用助理的员工占用的资源少得多。
- **1 GB 是上限，不是实际占用**：任务大部分时间在等模型回复，这时不运行沙箱，几乎不占内存；只有执行命令时才用到几十到几百 MB。所以表中按 1 GB 估的内存偏保守。上线后在 "系统状态" 观察实际内存，确有富余时可以把同时执行数调大，同样的机器能支持更多人。
- **CPU**：每个正在执行命令的助理电脑默认最多用 1 核；核数按同时执行数的一半左右配置，其余留给数据库与平台。
- **硬盘**：每位员工一个工作区（默认上限 2 GB），稀疏文件，按实际写入占用。按 "系统与数据库约 50 GB + 一般使用的员工数 × 工作区上限 × 2" 估算，留出增长与备份前复制的余量；调低工作区上限可以相应减少。
- **数据库内存**：16 GB 及以上的档位，在 compose 的 `db.command` 里加 `-c shared_buffers=<约内存的 1/8>`（例如 32 GB 机器设 `4GB`）与 `-c effective_cache_size=<约内存的 1/2>`；平台与数据库同机，不要按数据库独占时的 25% 设置。
- **模型接口**：同时执行的任务越多，对模型服务的并发请求也越多。按同时执行数确认模型服务的限流（每分钟请求数、每分钟 token 数）与费用预算，这一项常常比机器先到上限。
- **超过表中人数**：先按大型企业档部署，上线后按实测（见管理员手册 "评估同时执行数"）再决定。
- 这些档位是规划估算，还没有在每一档硬件上做压测。

## 15.4 升级

- 平台版本号：语义化版本。同一大版本内保证 DSL 兼容、平台库可在线升级。
- 单 compose 升级：先按 15.5 停服备份 `./data`，再 `docker compose pull && docker compose up -d`；入口脚本每次启动自动执行 `zeokeel upgrade`（失败时不进入 `serve`），并只读挂载新镜像内的 `sandbox.img`（新的 `<sha256>`）；不需要手工升级数据库或导入 rootfs。`zeokeel upgrade --dry-run` 仍可用于本地诊断。
- 旧部署方式不再属于本版交付；使用企业外部 PostgreSQL/多实例滚动升级时，数据库迁移规则仍按本节执行。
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
| 单 compose 部署（唯一交付形态，ADR-454） | `docker compose down` 后复制整个 `./data`：`pgdata`（数据库）、`files`（附件）、`users`（工作区与 `.disks/*.img` 磁盘镜像）、`connectors`、`secrets`（KEK/数据库口令/初始化标记，KEK 另需离线保管）、`caddy`；配合停止服务保证数据库与 loop 挂载镜像一致。rootfs 不在 `./data`，由镜像提供，不备份。恢复：同版本 compose + `./data` 备份 → `docker compose up -d` → `docker compose exec zeokeel zeokeel doctor --after-restore`；没有备份 sidecar、backup/restore 脚本或 `.env`。步骤见 `docs/user/restore.md` | 企业运维 |

- 恢复演练：用户文档 `docs/user/restore.md`（停服务 → 恢复 `./data` → 启动 → `doctor --after-restore` → 验证）；`zeokeel doctor --after-restore` 检查附件引用完整性（`files` 中 `ready` 状态的文件在存储中都存在），以及助理工作区与磁盘镜像（检查项 `workspaces`「助理工作区与磁盘镜像完整」：数据库登记的用户工作区目录在 `runtime.users_dir` 下存在，image 模式下 `.disks/<user>.img` 存在；运行时不可用时为 INFO 跳过；ADR-298）。KEK 不在任何备份内，必须离线另存。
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
- 访问日志：每个 HTTP 请求一条（方法、路由模板而非原始路径、状态码、耗时、大小）；`request_id` 与响应头 `X-Request-Id`、错误的 `traceId`、`platform.call_log.trace_id` 是同一个编号（ADR-467）。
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

规则文件为 `deploy/prometheus/zeokeel-alerts.yaml`（在仓库中维护，不随 Release 附件发布；按需加载到监控系统），每条告警的 `description` 用业务语言写明去哪个页面处置。系统状态页（`/admin/system`，`platform.system.status` 的 `health` 段）同时给出"助理 / 用量与计费 / 运行环境"三张健康卡，口径与上述告警一致：助理卡在近 24 小时阻塞任务 > 20 时为"需要关注"；计费卡在开启拦截且缺组织预算或当前模型价目时为"需要关注"；运行环境卡在近 15 分钟有失败的会话运行时为"需要关注"，未启用时显示"未启用"及原因（ADR-248）。运行环境卡另显示「磁盘配额：硬限制 / 软限制」（`health.runtime.diskMode` / `diskReason`），软限制时附业务化说明与 `zeokeel runtime doctor` 处置提示，但不改变卡片状态（ADR-270）。三张卡下方是「运维检查」卡（已实现，ADR-481）：数据为 `health.ops`，`checks` 与 `zeokeel doctor` 的 `sandbox_rootfs` / `disk_space` / `queue_health` 是同一实现（由 `cmd/zeokeel` 注入平台，每次请求现算），`failedJobs` 为近 24 小时最终失败的后台任务（新的在前，≤ 20 条，`last_error` 截断 300 字，按纯文本显示）；有 error 为 "有错误"，有 warning 或失败任务为 "需要关注"，有失败任务时给 "查看后台任务"（`/admin/jobs`）。这些状况仍不进 `/readyz`。

## 15.9 健康检查

| 端点 | 含义 |
|---|---|
| `/healthz` | 进程存活 |
| `/readyz` | 数据库可连接、快照已加载、未处于关闭中；失败时负载均衡摘除该实例 |

- `/readyz` 只放 "本实例此刻不能接请求" 的检查。磁盘剩余空间、队列积压与失败、业务行对账不一致属于需要运维处理但不应摘除实例的状况（全部实例共用同一存储与队列，摘除只会扩大故障），只在 `zeokeel doctor`（15.2.1）中以警告给出（ADR-474）。

**HTTP 服务超时（ADR-474）：** 主端口与独立指标端口的 `http.Server` 设 `ReadHeaderTimeout` 10 秒、`IdleTimeout` 120 秒；不设整体 `ReadTimeout` / `WriteTimeout`（会截断 SSE 与大文件下载）。请求体读超时按路由（`httpx.BodyReadTimeout`，只对有请求体的请求生效，每次读取续期）：普通请求两次读取间隔 30 秒、总时长 2 分钟；上传（`/files/`、`/agent/files/`）两次读取间隔 60 秒、总时长不限。流式写出：SSE（`/api/call` 流式响应、Agent 事件流、机器人网页嵌入）每次写事件或心跳前把写截止时间设为 30 秒后，超时或写失败即关闭流、停止心跳，生产方的 Emit 返回错误，之后的 Emit 立即返回 "流式响应已结束"；附件本地直出每写一块续期，空闲写超时 60 秒；工作区文件下载、预览与打包下载（`/agent/files/<令牌>`）同样每次写出前续期，空闲写超时 60 秒（`httpx.WriteIdle`，ADR-481）。

## 15.10 分区表维护

| 表 | 分区粒度 | 预建 | 过期删除 |
|---|---|---|---|
| `platform.audit` | 按月 | 未来 3 个月 | 超过 `audit.retention_days`（默认 365 天）的整月分区删除 |
| `app_<key>_sys.audit` | 按月 | 未来 3 个月 | 同上；测试环境固定 30 天（第 6.20.4 节） |
| `app_<key>_sys.record_history` | 按月 | 未来 3 个月 | 不自动删除 |
| `app_<key>_sys.inbound_log` | 按月 | 未来 3 个月 | 整月早于 30 天的分区删除；其余到期行由 `inbound_log_cleanup` 按行删除（ADR-532） |
| `platform.call_log` | 按天 | 未来 7 天 | 超过 `call_log.retention_days`（默认 180 天）的分区删除 |
| `platform.sandbox_egress` | 按月 | 未来 3 个月 | 超过配置 `runtime.egress.retention_days`（默认 180 天）的整月分区删除；保留期内不足整月的过期行由运行时 GC 按行删除（第 20.2.6 节） |
| `platform.agent_activity` | 按月 | 未来 3 个月 | 超过 `agent.activity_retention_days`（默认 180 天）的整月分区删除 |
| `platform.usage_record` | 按月 | 未来 3 个月 | 不按分区删除；明细按 `billing.usage_retention_days` 逐行清理（第 21.16.8 节） |
| `platform.billing_ledger` | 按月 | 未来 3 个月 | 永久保留 |
| `platform.notification`、`connector_call`、`sandbox_exec_result`、`user_runtime_event`、`agent_auto_rule_hit` | 按月（分区列依次为 `created_at`、`created_at`、`started_at`、`at`、`at`） | 未来 3 个月 | 超过 `retention.records_days`（默认 180 天，不少于 30 天，0 = 永久）的整月分区删除；不足整月的到期行与历史分区里的行由 `run_records_retention` 按行删除（第 15.10.1 节，ADR-530） |

- **哈希分区（ADR-531）：** 按所属对象增长、不按时间过期的明细表（助理消息、任务事件、回合记录、检查点、后台命令、待办、知识页版本）按所属对象 ID `HASH` 分为 32 个分区，在迁移中一次建齐，不需要维护任务预建或删除，也不登记在 `store.PlatformPartitions`；`zeokeel doctor` 的分区检查只查按时间范围分区的表。按所属对象查询（`WHERE task_id = …`）只访问一个分区；只按 `id` 查询时访问每个分区的主键索引。

- **网络日志的最短保留期（ADR-525）：** 平台与应用审计、调用日志、出网记录、助理行为记录属于网络日志，《网络安全法》第二十一条要求留存不少于六个月。这几项保留天数设置只接受 0（永久保留）或不小于 180 的整数（`platform.settings.update` 拒绝其他值）；库中已有的、或配置文件中更小的值按 180 天执行。
- 平台分区表统一登记在 `store.PlatformPartitions`，应用分区表在 `store.AppPartitions`；初始化、`zeokeel upgrade`（平台库迁移同一事务内；应用系统表升级时）、`zeokeel serve` 启动（调度器启动时，只补建不删除）与每日维护都按清单补建分区（ADR-525）。
- 所有分区表主键为 `PRIMARY KEY (id, <分区列>)`（分区键必须包含在唯一约束中）。因此不能再按 `id` 单列 `ON CONFLICT` 去重：确定 ID 的通知写入先按 ID 取事务级咨询锁，再以 `NOT EXISTS` 判断（ADR-530）。
- **应用系统表的哈希分区（ADR-533）：** `flow_step`、`approval_task`（按 `instance_id`）与 `posting_entry`（按 `source_id`）也分为 32 个哈希分区，登记在 `store.AppHashPartitions`。新建应用（含测试环境）建表后立即转换（表为空，几乎不耗时）；`zeokeel upgrade` 升级旧应用时复制数据（`store.HashPartitionTable`，可重复执行，已是分区表时跳过）。每个应用每个环境因此多出 96 个分区表。
- **哈希分区的查询代价（ADR-539）：** 不带分区键的查询要在 32 个分区各扫一次索引再归并，本机实测按非分区键取最新 20 条约为不分区的 5.6 倍（0.08 → 0.45 ms）。写新语句时，分区键已知就写进 `WHERE`。
- **实体表的哈希分区（ADR-534）：** 被外键引用的 `agent_task`、`assistant_conversation`、`bot_conversation` 按 `id` 分区（引用它们的外键不变），`bot_message` 按 `conversation_id`。不含分区键的唯一约束放在辅助表的主键上：任务的两项由触发器 `agent_task_unique_sync` 维护（本项目唯一的触发器；只在行进入或离开约束范围、或键改变时改辅助表，续租不触碰），机器人的两项由写入语句在同一条语句里先占辅助表的键。
- **哈希分区的升级（ADR-531）：** 哈希分区不能把原表直接挂成分区，迁移 `0080_partition_hash_owner` 复制数据：原表改名为 `<表>_old`，建分区表并复制全部行，再批量建主键、唯一约束、索引与外键（外键一次性校验），最后删掉原表。耗时与这几张表的数据量成正比（复制加建索引，约每千万行数分钟），在升级停机窗口内完成；升级前必须备份。
- **已有表改为分区表（ADR-528、ADR-530）：** 迁移把原表改名为 `<表>_legacy`，以 `FOR VALUES FROM (MINVALUE) TO (<上界>)` 挂到新建的分区表上，不复制数据；上界是升级当月的下月初（UTC）。补建分区与 `zeokeel doctor` 都跳过历史分区覆盖的月份；历史分区不按名称过期，按表的保留规则逐行清理（流水永久保留）。挂上时要在原表上建一次 `(id, at)` 唯一索引并校验范围，耗时与表大小成正比（约每千万行 1 分钟量级），在升级停机窗口内完成。
- 维护任务（第 11.6 节，每天 03:30，队列 `maintenance`）使用 **migrator 池**，在事务内以 `SET LOCAL ROLE` 切换到表的 owner 角色执行 DDL：平台表用 `zeokeel_platform_owner`，应用表用 `zeokeel_app_<key>_owner`。runtime 与 worker 池没有 DDL 权限，不得执行分区维护。
- **兜底分区（ADR-525）：** 每张分区表都有 `DEFAULT` 分区 `<表>_default`。维护任务长期未运行时，写入落进兜底分区而不报错。补建分区在一个事务内进行：先以 `SHARE ROW EXCLUSIVE` 锁住兜底分区（只阻塞落进兜底分区的写入，防止搬行之后又有同范围的行落进来），除当前与预建周期外，兜底分区里出现的每个周期（包括维护停摆期间的过去周期）都补建分区：先建独立表、把这些行从兜底分区搬过去，再 `ATTACH PARTITION`，不丢行；过去周期的分区若已过保留期，随后按分区删除（ADR-529）。读取某张表的保留天数失败（数据库错误或值不是非负整数）时，该表本轮不删除任何分区并记录错误，不退回默认值（ADR-529）。`zeokeel doctor` 的分区检查列出缺少的预建分区与兜底分区，并在兜底分区有数据时提示（按 `pg_stat_all_tables` 统计判断，不扫描表）。
- **父表统计（ADR-538）：** 预建与删除完成后，对平台与各应用系统 schema 中的全部分区表（含哈希分区表）执行 `ANALYZE (SKIP_LOCKED) ONLY <父表>`（每个 schema 一个以其 owner 执行的事务）。autovacuum 不分析分区表的父表；`ONLY` 只更新父表的统计（仍对全部分区采样），各分区仍由 autovacuum 分析。
- 新建分区：`CREATE TABLE IF NOT EXISTS <表>_<yyyymm> PARTITION OF <表> FOR VALUES FROM (…) TO (…)`。新分区自动获得父表的分区索引；RLS 策略与授权不会继承到分区，分区一律只经父表访问，RLS 与授权在父表上生效，分区无需单独授权。
- 删除分区：每个过期分区一个短事务，`lock_timeout = 5s`，`ALTER TABLE <表> DETACH PARTITION <分区>` 后 `DROP TABLE <分区>`；拿不到锁时跳过，第二天再删。有兜底分区的表不允许 `DETACH … CONCURRENTLY`（PG 报 "cannot detach partitions concurrently when a default partition exists"），因此使用普通 `DETACH`，它只短暂持有父表锁。

### 15.10.1 运行记录保留（ADR-527）

`retention.records_days`（默认 180 天；0 = 永久保留；其余不少于 30 天）控制下列运行记录的保留期。系统任务 `run_records_retention`（每天 04:50）按批（每批 5,000 行，每批一个短事务）删除早于保留期的行。其中通知、连接器调用、沙箱执行结果、运行时事件、规则命中记录是按月分区表（ADR-530）：整月过期的分区先由分区维护（03:30）整个删除，本任务只删剩下的到期行（当月分区里不足整月的部分、历史分区 `<表>_legacy` 与兜底分区里的行）。分区表上 `ctid` 只在单个分区内唯一，按批删除的外层 `DELETE` 带同样的过期条件，别的分区里 `ctid` 相同的未到期行不会被删：

| 表 | 删除条件 |
|---|---|
| `notification` | `created_at` 早于保留期 |
| `todo` | 已结束（`status <> 'open'`）且 `done_at` 早于保留期；未完成的待办不删 |
| `connector_call` | `created_at` 早于保留期 |
| `sandbox_exec_result` | `started_at` 早于保留期 |
| `user_runtime_event` | `at` 早于保留期 |
| `agent_routine_run` | `created_at` 早于保留期 |
| `agent_auto_rule_hit` | `at` 早于保留期 |

助理对话（`assistant_conversation`、`assistant_message`）与助理任务（任务、回合、事件、检查点）不在此列，不自动删除（员工自己删除或离职清理时删除，第 21.17.3 节）。网络日志（审计、调用日志、出网记录、助理行为记录）按第 15.10 节的分区保留。计费明细按 `billing.usage_retention_days` 清理，资金流水永久保留（第 21.16 节）。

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

1. **环境：** 验收用第 1.5 节的硬件（zeokeel 单实例 8 vCPU / 16 GB，PG 同规格独立部署）；其他硬件上的结果标注为 "本机基线"，记录 CPU、内存、PG 参数、数据规模与压测机是否同机。夜间 CI 在 GitHub 托管 runner 上以缩小档运行（`PERF_PROFILE=ci`，造数 20 个应用、1000 用户、每应用 5000 条；read 300、write 60、mcp 150 次/秒，concurrent 150 在线；阈值不变），结果是本机基线（ADR-483）。PG 启用 `pg_stat_statements`（`shared_preload_libraries`）。`server.trusted_proxies` 包含压测机地址（500 并发登录需要带 `X-Forwarded-For` 绕开按 IP 的登录限流，第 9.2.1 节）。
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
