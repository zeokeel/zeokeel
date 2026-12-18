# 安装与部署

本文面向平台管理员（企业 IT）。所有内容以规格第 15 章为准，涉及的其他章节在括号中注明。

## 1. 环境要求

| 项目 | 要求 | 依据 |
|---|---|---|
| 操作系统 | Linux x86_64；二进制静态链接，不依赖 cgo（v1.0.0 发布只提供 amd64，见 ADR-453） | 第 2.1 节 |
| PostgreSQL | **19.0 及以上**，不支持 18 及以下 | 第 2.1 节、ADR-012 |
| 数据库认证 | 平台登录角色必须使用 SCRAM：`password_encryption = scram-sha-256`，`pg_hba.conf` 使用 `scram-sha-256` | 第 2.1、15.3.2 节 |
| 数据库扩展 | 不需要任何扩展（`pgvector` 仅 P2 语义检索可选） | 第 2.1.2 节 |
| 同一 PG 集群 | **只允许一套部署**；测试与生产必须使用不同的 PG 集群 | 第 4.2 节、ADR-013 |
| 附件存储 | 本地磁盘（多实例时必须是共享文件系统）或 S3 兼容存储 | 第 13.1.1 节 |

## 2. 部署形态

| 形态 | 交付物 |
|---|---|
| 单机 | 二进制 + systemd unit；或 `docker compose`（zeokeel + postgres:19） |
| 多实例 | 容器镜像 + 负载均衡（无需会话粘滞；浏览器插件的连接码、在线状态与动作都经数据库在实例间共享，负载均衡只需支持 WebSocket，见 [管理员手册](admin.md#14-浏览器插件)）+ 企业 PG 高可用集群 + 共享文件系统或 S3 |
| Kubernetes（P1） | Helm chart |
| 离线 | 发布包包含二进制、镜像 tar、前端资源（已内嵌）、jieba 词典；不需要访问外网 |

（第 15.3.1 节）

仓库中的部署示例：`deploy/systemd/`、`deploy/compose/`、`deploy/helm/`、`deploy/config/zeokeel.example.yaml`、`deploy/prometheus/`。

## 3. 离线安装

离线发布包已包含运行所需的全部文件（第 15.3.1 节），安装过程不访问外网：

1. 把离线综合包 `zeokeel_<版本>_offline_linux_<arch>.tar.gz` 拷贝到目标服务器并解压；解压后的目录同时
   包含二进制与对应架构的镜像 tar（`zeokeel_<版本>_image_linux_<arch>.tar.gz`）。
2. 二进制部署：把 `zeokeel` 放到 `PATH` 中，安装 systemd unit。
   容器部署：用 `docker load -i zeokeel_<版本>_image_linux_<arch>.tar.gz` 导入镜像 tar。
3. 前端资源已内嵌在二进制中，无需单独部署；jieba 词典随包提供（第 13.2.1 节）。
4. 按下文 "首次安装" 继续。

## 4. 首次安装

以下步骤对应第 15.3.2 节。

### 4.1 准备数据库（DBA，超级用户执行）

```sql
SET password_encryption = 'scram-sha-256';
CREATE ROLE zeokeel_admin LOGIN CREATEROLE BYPASSRLS PASSWORD '<安装人员设定>';
CREATE DATABASE zeokeel OWNER zeokeel_admin;
GRANT pg_read_all_stats TO zeokeel_admin WITH ADMIN OPTION;
```

- `zeokeel_admin` 只在 `init`、`upgrade`、`user reset-password` 时使用，**不写入**运行时配置文件（第 4.2.1 节）。
- 此后 `init`、`upgrade` 与运行时都不再需要超级用户。

### 4.2 生成主密钥（KEK）

```bash
openssl rand -base64 32 > kek
```

KEK 必须离线妥善保管，**丢失后加密数据无法恢复**（第 15.5 节）。

### 4.3 编写配置文件

默认位置 `/etc/zeokeel/zeokeel.yaml`，或用 `--config` 指定。最少需要：

```yaml
server:
  listen: ":8080"
  public_url: "https://zeokeel.example.com"   # 必须；OAuth、MCP 资源标识、邮件链接都依赖它
database:
  url: "postgres://zeokeel_runtime@db:5432/zeokeel?sslmode=verify-full"
  runtime_password_file: /run/secrets/runtime_pw
  migrator_url: "postgres://zeokeel_migrator@db:5432/zeokeel?sslmode=verify-full"
  migrator_password_file: /run/secrets/migrator_pw
security:
  kek_file: /run/secrets/kek
files:
  backend: local
  local:
    dir: /var/lib/zeokeel/files
```

配置规则（第 15.1 节）：

- 优先级从低到高：内置默认值 → 配置文件 → 环境变量（`ZEOKEEL_` 前缀，`.` 换成 `__`，如 `ZEOKEEL_DATABASE__URL`）→ 命令行参数。
- 敏感项（数据库密码、KEK、S3 密钥）支持 `*_file` 形式，从文件读取。
- 启动时校验全部配置，有任何错误都拒绝启动并列出全部问题。
- 全部配置项见第 15.1.2 节；运行时可调整的业务设置不在配置文件中，见 [管理员手册](admin.md#6-平台设置)。

### 4.4 初始化：`zeokeel init --api-group`

```bash
zeokeel init --config /etc/zeokeel/zeokeel.yaml \
  --api-group paas.example.com \
  --admin-url 'postgres://zeokeel_admin@db:5432/zeokeel?sslmode=verify-full' \
  --admin-db-password-file /run/secrets/zeokeel_admin_pw \
  --admin-username admin \
  --admin-password-file /run/secrets/platform_admin_pw \
  --migrator-password-file /run/secrets/migrator_pw \
  --runtime-password-file /run/secrets/runtime_pw
```

| 参数 | 说明 |
|---|---|
| `--api-group <域名>` | **必填，初始化后不可修改。** 应当是企业实际控制的域名。要求：只含小写字母、数字、`-`、`.`，至少一个 `.`，总长 ≤ 63。DSL 的 `apiVersion`（如 `paas.example.com/v1`）、注解前缀、事件类型前缀都由它派生（第 5.2.4 节） |
| `--admin-url` | 必填。`zeokeel_admin` 的连接串，**不得包含密码**（含密码时拒绝执行） |
| `--admin-db-password-file` | `zeokeel_admin` 的密码文件；省略时在终端交互输入（非交互环境下省略会报错） |
| `--admin-username` / `--admin-password-file` | 首个**平台管理员**（业务账号），省略时交互输入。与数据库角色 `zeokeel_admin` 无关 |
| `--migrator-password-file` / `--runtime-password-file` | 把随机生成的 `zeokeel_migrator`、`zeokeel_runtime` 密码写入这两个文件；省略时在终端**只显示一次** |

`init` 在一个事务中完成，失败则整体回滚。它会：检查同集群单部署（已有 `zeokeel_migrator`、`zeokeel_runtime` 或任何 `zeokeel_platform_*` / `zeokeel_app_*` 角色时拒绝执行）；创建登录角色与平台角色、`platform` schema 与平台表；写入 `system` 用户、部署 ID、API 组名、首个平台管理员、数据密钥与令牌签名密钥（第 15.3.2 节第 4 步）。

应用的数据库角色不在 `init` 中创建，而是在创建应用时由平台自动创建（第 6.19 节）。

### 4.5 诊断：`zeokeel doctor`

```bash
zeokeel doctor --config /etc/zeokeel/zeokeel.yaml
```

检查项（第 15.2.1 节）：

| 检查 | 级别 |
|---|---|
| PG 版本 ≥ 19.0 | 错误 |
| 平台库结构版本与二进制兼容 | 错误 |
| 登录角色密码为 SCRAM 格式 | 错误 |
| 各角色属性（CREATEROLE、BYPASSRLS 等）与成员关系正确，无多余成员关系 | 错误 |
| 同集群单部署：集群中全部 `zeokeel_` 角色都属于本部署 | 错误 |
| 连接数预算：所有实例连接池上限之和 ≤ `max_connections` × 70% | 警告 |
| 共享文件目录可读写（多实例本地存储时） | 错误 |
| 实例时钟超前（比数据库时间快 2 秒以上） | 警告 |
| KEK 能解密全部数据密钥 | 错误 |
| 各应用快照可加载 | 错误（逐个应用列出） |
| API 组名与平台数据密钥存在 | 错误 |
| 未配置独立文件域名 `files.public_url` | 提示 |
| PG 19 升级后需要重建全文索引 | 警告 |
| 分区表未来 3 个月的分区存在 | 警告 |
| 表膨胀率 > 30% | 提示 |
| `--after-restore`：`ready` 状态的附件在存储中都存在 | 错误 |
| 用量与计费前置：开启计费拦截（`billing.enforce`）时组织预算与模型价目齐全 | 错误（只计量模式下为提示） |

有 "错误" 项时先处理再启动服务。

启用助理电脑（`runtime.enabled=true`）时，另需执行 `zeokeel runtime doctor`，见 [管理员手册：助理电脑](admin.md#13-助理电脑用户隔离运行时)。上线前还需由非作者验收人完成一次真实部署验收（doctor + 逃逸负向用例），见 [助理电脑上线验收](sandbox-acceptance.md)；通过前试点不开助理电脑。

### 4.6 启动：`zeokeel serve`

```bash
zeokeel serve --config /etc/zeokeel/zeokeel.yaml
```

- `server.roles` 为 `[api, worker]` 时（第 15.1.2 节示例），同一进程既处理请求也执行后台任务。
- 健康检查（第 15.9 节）：`/healthz` 表示进程存活；`/readyz` 表示数据库可连接、快照已加载、未处于关闭中，失败时负载均衡应摘除该实例。

### 4.7 配置反向代理

- 主域名 TLS 终止；转发 `X-Forwarded-For`、`X-Forwarded-Proto`。
- 在 `server.trusted_proxies` 中填写代理所在网段。
- 可选（推荐）：配置独立文件域名 `files.public_url`（如 `https://files.example.com`），并为它另加一个虚拟主机（第 13.1.5 节）。

安装完成后，用首个平台管理员登录 `server.public_url`。

## 5. 升级

平台使用语义化版本。同一大版本内保证 DSL 兼容、平台库可在线升级（第 15.4 节）。

1. **备份**（见下节）。
2. 预览：
   ```bash
   zeokeel upgrade --config /etc/zeokeel/zeokeel.yaml \
     --admin-url 'postgres://zeokeel_admin@db:5432/zeokeel?sslmode=verify-full' --dry-run
   ```
3. 执行：同上命令去掉 `--dry-run`。`upgrade` 升级平台库结构、各应用系统表，并把各应用 DSL 转换到新的存储版本（第 5.2.2 节）。
4. 滚动重启各实例。

注意：

- 二进制启动时检查平台库版本：库版本低于二进制要求时拒绝启动；高于要求但属于同一大版本时允许启动（便于滚动升级和回退到同一大版本内的更早小版本）；属于更高大版本时拒绝启动。
- 平台升级不直接修改业务表；业务表结构由应用的 DSL 发布与迁移管理。
- 升级 PostgreSQL 大版本后，如 `doctor` 提示需要重建全文索引，按提示处理（第 2.1.1 节）。
- **升级到含迁移 `0015_agent_platform` 的版本（Agent 平台）**：MCP 访问限制（原称"按人授权"）**只用于收紧**（ADR-198、ADR-233）：没有任何匹配的限制时，按应用自己的 MCP 开放度（`mcp.stage`）与客户端策略取值。升级后既有 MCP 客户端、API 令牌、CLI、服务账号的调用**不会**变成 forbidden，不需要补授权；要禁止某人或某部门经 MCP 访问，显式设置一条 `off` 限制。另外任务通知新增 `agent_task` 类型、助理会话可以不属于任何应用，均为向后兼容的扩展。

### 5.1 升级到带"个人助理"的版本（第二轮及以后）的注意事项

| 变化 | 升级时要做什么 |
|---|---|
| 平台库迁移 `0016`–`0021`（待确认结果回灌、同会话执行约束、计费计量、浏览器设备、外部内容标记、会话命令规则），以及之后版本新增的迁移 | 不需要手工操作，`zeokeel upgrade` 按版本自动执行 |
| 计费总开关 `billing.enforce` **默认关闭**（ADR-196） | 只记录用量、不拦截：升级后构建助手、数据问答与个人助理照常可用，没有价目的模型按 0 元记录。需要按预算拦截时，先在"平台管理 → 用量与计费"设置组织预算与模型价目，再开启拦截；`zeokeel doctor` 会检查前置 |
| 浏览器插件总开关 `browser.enabled`（默认开，ADR-194） | 不想让员工连接浏览器时，在"平台管理 → 浏览器插件"关闭；关闭后立即断开全部插件 |
| 助理电脑（用户隔离运行时）**默认关闭** | 不启用则无需任何操作。启用见 [管理员手册：助理电脑](admin.md#13-助理电脑用户隔离运行时)：容器部署叠加 `deploy/compose/docker-compose.sandbox.yaml`，Helm 设置 `runtime.sandbox.enabled=true`，并导入 rootfs、执行 `zeokeel runtime doctor` |
| 新增 Prometheus 指标与告警（Agent 任务、预算拒绝、沙箱） | 重新加载发布包中的 `deploy/prometheus/zeokeel-alerts.yaml`（Helm 的 PrometheusRule 随 chart 更新） |

## 6. 备份与恢复

| 对象 | 方式 | 责任方 |
|---|---|---|
| 数据库 | 企业现有 PG 备份方案（推荐 pgBackRest：全量 + WAL 归档，支持时间点恢复） | 企业 DBA |
| 附件（本地） | 文件级备份 `files.local.dir`；**先备份数据库，后备份文件**（文件按内容哈希寻址，多出的文件无害） | 企业运维 |
| 附件（S3） | 开启桶版本控制 | 企业运维 |
| KEK | 离线保管 | 企业安全 |
| 单个应用 | `zeokeel app export`（逻辑导出） | 应用管理员 |

（第 15.5 节）

单个应用的导出与导入：

```bash
zeokeel app export crm --out crm.zeokeel.tar.zst        # DSL + 数据 + 附件
zeokeel app import crm.zeokeel.tar.zst --key crm2       # 可选 --key 指定新 key
```

导入时 DSL 的 API 组名会改写为本部署的组名。也可以在界面中使用 "应用管理" 的导出、导入（能力 `platform.app.export` / `import`）。

**恢复后检查：**

```bash
zeokeel doctor --config /etc/zeokeel/zeokeel.yaml --after-restore
```

检查附件引用完整性（数据库中 `ready` 状态的附件在存储中都存在），启用了助理电脑时还检查助理工作区与磁盘镜像（`workspaces`）。

**compose 小规模部署的开箱备份：** 没有企业 DBA 时，可以叠加 `deploy/compose/docker-compose.backup.yaml`，启用定时备份 sidecar（`pg_dump -Fc` + 附件 + 助理工作区，按天保留）。恢复步骤与演练见 [备份与恢复演练](restore.md)。KEK 不在备份内，必须离线另存。

**表膨胀整理（可选）：** 大批量回填或清理后，`doctor` 会报告膨胀率超过 30% 的表。由 DBA 在低峰期以 `zeokeel_migrator` 连接，`SET ROLE` 到表的属主角色后执行 `REPACK (CONCURRENTLY)`。该操作不能在事务块中执行，且**不得**在该应用有进行中的迁移、回填、导出或长事务时执行。完整限制见第 15.5 节。

## 7. KEK（主密钥）管理

KEK 用于加密平台的数据密钥（DEK），DEK 再加密 IdP 密钥、TOTP 种子、Webhook 与连接器密钥、OAuth 签名私钥、AI 助手 API Key 等（第 4.4 节）。

### 7.1 配置

- 只有一个版本时：`security.kek_file: /run/secrets/kek`（版本号视为 1）。
- 轮换期间：`security.kek_files` 同时列出新旧版本（与 `kek_file` 二选一）：

```yaml
security:
  kek_files:
    - {version: 1, file: /run/secrets/kek_v1}
    - {version: 2, file: /run/secrets/kek_v2}   # 新建的 DEK 使用版本号最大的 KEK
```

### 7.2 轮换（P1）

更换 KEK 只能通过 CLI，没有对应的界面或 MCP 能力。它只重新加密 DEK，不需要重新加密业务数据。

1. 生成新 KEK：`openssl rand -base64 32 > kek_v2`。
2. 把全部实例的配置改为 `kek_files` 同时包含新旧两个版本，滚动重启。
3. 执行：
   ```bash
   zeokeel rotate-kek --config /etc/zeokeel/zeokeel.yaml --new-kek-file /run/secrets/kek_v2
   ```
4. 确认 `platform.data_key` 中不再有 `kek_version` 为旧版本的行；`zeokeel doctor` 的 KEK 检查通过。
5. 再次滚动更新配置，删除旧版本。

## 8. 其他运维命令

| 命令 | 说明 |
|---|---|
| `zeokeel version` | 版本、提交、构建时间、支持的 PG 范围、DSL 版本 |
| `zeokeel user reset-password <用户名>` | 紧急重置管理员密码（需要 `--admin-url`，以 `zeokeel_admin` 连接） |
| `zeokeel files migrate --from local --to s3` | 附件从本地迁移到 S3，逐个复制并校验哈希，完成后切换配置 |
| `zeokeel dsl validate <目录> [--api-group <域名>]` | 离线校验 DSL |
| `zeokeel dsl convert --to <版本> <目录>` | 离线转换 DSL 版本 |
| `zeokeel dsl schema --out <目录>` | 导出各 kind 的 JSON Schema（可用于编辑器补全） |
| `zeokeel dsl export <app> --out <目录>` | 导出应用当前发布版本的 DSL（保留注释与键顺序） |
| `zeokeel runtime doctor` | 助理电脑（用户隔离运行时）环境自检 |
| `zeokeel runtime rootfs import <tar>` / `list` | 离线导入、查看助理电脑的基础镜像（rootfs 发布物） |
| `zeokeel runtime gc [--dry-run]` | 回收过期运行时与空间（`serve` 每 5 分钟已自动执行，一般不需要手工运行） |

（第 15.2 节）

## 9. 可观测性

- **日志**：JSON 格式输出到标准输出；不会记录密码、token、Cookie、密钥与敏感字段值（第 15.6 节）。
- **指标**：Prometheus 格式，`/metrics`。`observability.metrics_listen` 为空时挂在主端口，仅允许 `trusted_proxies` 访问。指标清单见第 15.7 节。
- **追踪**：配置 `observability.otlp_endpoint` 后导出 OTLP 追踪。
- **告警规则**：发布包附带 Prometheus 规则文件（`deploy/prometheus/zeokeel-alerts.yaml`），包括任务积压、任务失败、outbox 积压、迁移暂停、连接池等待、实例失联、认证失败激增，以及助理任务阻塞激增、预算拒绝激增、助理电脑运行环境失败（第 15.8 节）。每条告警的含义与处置见 [管理员手册：监控与告警](admin.md#10-系统状态与监控)。

## 10. 部署须知：已接受的残余风险

按 ADR-014，以下取舍必须告知部署方：

- 撤销 OAuth 授权或吊销客户端后，已签发的 access token **最多 10 分钟内**仍然有效（有效期自然到期）；停用用户后最多约 60 秒内被拒绝（第 9.3.4 节）。
- 附件上传、下载令牌和确认重试的 `requestState` 在有效期内可以重复使用（下载令牌 60 秒）。
- 主站 CSP 允许 `style-src 'unsafe-inline'`（第 16.2 节）。
- 未配置独立文件域名时，附件与主站同源（下载一律 `attachment` + `nosniff` + `CSP: sandbox`）。S3 后端下载经 302 跳转到预签名 URL，无法附加 `nosniff` 与 CSP 响应头（第 13.1.5 节）。
- 读审计（含敏感字段读取）异步批量写入，进程崩溃时可能丢失最近 1 秒的读审计（第 10.8 节）。
- 脚本沙箱限制执行时间、调用栈深度、源码与输入输出大小，**不限制内存**（第 11.8 节）。
- 出站请求（Webhook、连接器、CIMD、模型地址、外部 MCP 服务）默认允许访问内网地址，不需要白名单；旧配置中的 `security.outbound_allowlist` 已废弃，保留不报错但不再生效，启动日志会提示可删除（第 16.6 节）。
