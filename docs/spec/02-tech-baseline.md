# 02 技术基线

所有版本于 **2026-12-10** 在官方来源（go.dev、postgresql.org、proxy.golang.org、npm registry、GitHub Releases）核实。
版本号是**开发起点的精确版本**：`go.mod`、`package.json`、锁文件必须与本章一致；升级遵循 2.7 节。
2027-01-02 按 Dependabot 5 个 PR 合入了 Go 模块、web 依赖、e2e、mermaid 与 json-schema-to-typescript 更新（ADR-560），本章表格与锁文件已同步到更新后的精确版本。

## 2.1 运行环境

| 组件 | 版本 | 说明 |
|---|---|---|
| Go | **1.27.5**（`go.mod`：`go 1.27`，`toolchain go1.27.5`） | 1.27 是当前最新稳定版；Go 官方只支持最近两个大版本（1.27、1.26）。1.28 预计 2027 年 2 月发布 |
| PostgreSQL | **19.0**（最低 19.0；支持 19.x 所有小版本） | 2026-11-19 发布，支持到 2031-11-19。**不支持 PG 18 及以下**。平台的三个登录角色（第 4.2.1 节）必须使用 SCRAM 认证：`password_encryption = scram-sha-256`，`pg_hba.conf` 使用 `scram-sha-256` 方法（MD5 自 PG 18 起弃用，PG 19 登录时告警）；`zeokeel doctor` 检查。同一 PG 集群只允许一套平台部署（ADR-013） |
| Node.js | **26.15.0 LTS**（构建前端用，运行时不需要） | 26 为当前 Active LTS，2029-04-30 停止维护 |
| Hugo | **0.154.5 extended**（只构建官网 `website/`，ADR-514；产品构建与运行不需要） | Cloudflare Pages 构建时用环境变量 `HUGO_VERSION=0.154.5` 指定 |
| pnpm | **12.28.0**（`latest` 标签；12.29.0 为 `next` 预发布，不采用） | |
| 操作系统 | Linux x86_64 / arm64（glibc 2.31+ 或 musl）；构建产物为静态链接二进制（`CGO_ENABLED=0`）。v1.0.0 发布只构建/发布 linux/amd64（ADR-453），arm64 源码可交叉编译但不在发布与门禁中 | 不依赖 cgo。**仅支持在 Linux 上构建/运行**：`internal/sandbox` 使用 Linux `x/sys/unix`（namespace/cgroup/overlay/netlink/`SO_PEERCRED`），不提供 macOS/Windows stub；非 Linux 开发机请在 Linux 容器内构建/测试（`GOOS=darwin/windows go build ./cmd/zeokeel` 不支持） |
| 容器基础镜像 | `debian:trixie-slim`（唯一运行时镜像） | 含本体二进制、启动入口、iproute2/nftables/e2fsprogs/curl/openssl 等；镜像内置 `/app/sandbox.img`（SquashFS + zstd 单层只读镜像，Debian trixie slim + bash/python3/node 等，含 `zeokeel-call`），由 CMake 目标 `sandbox-image`（`deploy/rootfs/build-rootfs.sh --format img`）构建（ADR-225、ADR-455、ADR-558）。启动代码只读 loop 挂载到 `/run/zeokeel/sandbox/<sha256>`，作为沙箱 overlay lowerdir；不落宿主机、不解压碎文件；rootfs 来源、版本与许可证须并入 SBOM（第 17.4 节）。不再发布单独 rootfs 发布物，也不需手工导入 rootfs；不再有 `-sandbox` 变体镜像 |

### 2.1.1 为什么要求 PostgreSQL 19

| 依赖的能力 | 引入版本 | 用在哪里 |
|---|---|---|
| `GRANT … WITH INHERIT/SET` 控制角色成员关系；收紧的 CREATEROLE（只能管理自己创建的角色；只有自身具有 BYPASSRLS 的角色才能创建带 BYPASSRLS 的角色） | 16 | 三个登录身份的隔离、`zeokeel_migrator` 创建应用角色（第 4.2 节） |
| 内置 `uuidv7()` | 18 | 业务表 `id` 默认值 |
| NOT NULL 约束可以 `NOT VALID` 后再 `VALIDATE` | 18 | 在线新增 NOT NULL（第 6.9 节：expand 中 `ADD CONSTRAINT … NOT NULL … NOT VALID`，online 中 `VALIDATE`） |
| `RETURNING OLD/NEW` | 18 | 写入管道第 11 步 `UPDATE … RETURNING old.*, new.*` 一次取得新旧值，用于变更历史和事件（第 7.5 节） |
| 异步 I/O（`io_method`） | 18 | 回填、大表扫描性能 |
| `REPACK (CONCURRENTLY)` | 19 | 大批量回填后在线整理表膨胀（第 15 章） |
| `INSERT … ON CONFLICT DO SELECT … RETURNING` | 19 | 幂等占位（第 10.7 节）。计数器取号使用 `ON CONFLICT DO UPDATE`（第 7.10 节），不依赖此特性 |
| `COPY TO` 输出 JSON | 19 | 应用导出 |
| `log_lock_waits` 默认开启 | 19 | 迁移锁等待排查 |

**PG 19 升级注意：** PG 19 起全文检索和 pg_trgm 按数据库的 locale provider 分类字符。若数据库使用 ICU 或 builtin provider 且与 LC_CTYPE（尤其是 C）行为不同，用 pg_upgrade 从旧版本升级后，官方建议重建全文检索和 pg_trgm 相关索引，并**重新计算已存储的 tsvector 值**。本平台的 `search_doc.tokens` 是存储的 tsvector（中文分词在应用层完成，见第 2.2.3 节、第 13.2.1 节，但 `to_tsvector('simple', …)` 仍使用默认解析器），因此此时**必须**由回填任务重建 `search_doc`（重新执行 `to_tsvector('simple', …)`），单独执行 `REINDEX` 不够。libc provider 的数据库不受影响。`zeokeel doctor` 检查 `pg_database.datlocprovider` 与升级记录后给出提示（第 15.2.1 节）。

PG 19 的其他不兼容变化（`standard_conforming_strings` 强制开启、`max_locks_per_transaction` 默认 128、JIT 默认关闭、移除 RADIUS 认证、`io_workers` 被替换）不影响平台功能；运维调整参数时参考 PG 19 发布说明。

### 2.1.2 PostgreSQL 扩展

| 扩展 | 版本 | 是否必须 | 说明 |
|---|---|---|---|
| `pgvector` | 1.0.0 | 否（P2 语义检索） | 支持 PG 15+，官方提供 PG 19 镜像 |
| 其他任何扩展 | — | **禁止依赖** | 企业 DBA 往往不允许安装扩展 |

中文分词扩展（zhparser、pg_jieba）**不采用**：pg_jieba 已停止维护（2022-11 后无提交）；zhparser 仍在维护（2026-11 有提交），但需要安装扩展；平台不采用，也不作为可选后端（ADR-011，第 19 章 Q3 已关闭）。中文分词改在应用层完成（第 2.2.3 节、第 13.2.1 节）。

### 2.1.3 沙箱基础镜像内的第三方程序（非 Debian 包）

沙箱 rootfs 发布物（第 20.9.1 节）里除 Debian 官方包外，另有以下独立程序。它们只在员工沙箱里作为独立进程运行，不链接进平台主程序；来源 URL 与 sha256 锁定在 `deploy/rootfs/sources.lock`（Python 包在 `pip-requirements.txt`），构建时校验，随 rootfs 并入 SBOM（第 17.4 节）。

| 程序 | 版本 | 许可证 | 来源 | 用途 |
|---|---|---|---|---|
| Node.js（含 npm 11.21.3、npx） | 26.15.0 | MIT | nodejs.org 官方二进制 | 运行脚本；npx 启动命令型 MCP |
| corepack | 0.37.0 | MIT | registry.npmjs.org 官方 tgz（Node 25 起官方包不再自带） | pnpm / yarn 启动器（首次运行按 npm 源下载对应版本到工作区缓存），ADR-417 |
| uv / uvx | 0.13.15 | MIT OR Apache-2.0 | astral-sh/uv GitHub 官方发布的单文件二进制 | Python 包与命令行工具管理；uvx 启动命令型 MCP，ADR-417 |
| python-pptx | 1.0.2 | MIT | PyPI（哈希锁定） | 生成 PPT，ADR-363 |
| OfficeCLI | 1.0.165 | Apache-2.0 | iOfficeAI/OfficeCLI GitHub Release 官方编译好的单文件二进制 `officecli-linux-x64`（自带 .NET 运行时；按官方 `SHA256SUMS` 校验，sha256 锁定在 `sources.lock`） | 助理读写 docx/xlsx/pptx 的主力工具，ADR-458 |
| pdfplumber | 0.11.9（`pip-requirements.txt` 锁定；0.11.10 起要求 Pillow ≥ 12，trixie 为 11.1） | MIT | PyPI（哈希锁定） | PDF 表格提取（Debian 无包），ADR-458 |
| pdfminer.six | 20251230（pdfplumber 0.11.9 要求的固定版本；Debian 的 python3-pdfminer 为 20221105，不安装） | MIT | PyPI（哈希锁定） | pdfplumber 的依赖，ADR-458 |
| pypdfium2 | 4.30.1（amd64、arm64 两个 wheel 哈希） | Apache-2.0 / BSD-3-Clause（内含 PDFium） | PyPI（哈希锁定） | pdfplumber 的页面渲染依赖，ADR-458 |
| OfficeCLI 官方技能 | 与二进制同一标签 | Apache-2.0 | 同仓库同标签源码归档里的 `skills/` 与 `SKILL.md`（sha256 锁定） | 随 rootfs 提供的工具技能（第 20.4.4.1 节），正文不改，ADR-459 |

pipx 不预装：`uvx` / `uv tool install` 覆盖同样的用途（隔离环境里运行 Python 命令行工具）且更快；员工确有需要可在沙箱里 `pip install pipx`（ADR-417）。

### 2.1.4 连接器包内的第三方程序

连接器包（第 23.5.1 节）里是厂商官方的命令行工具，发布时单独构建，随本体镜像内置为 `/app/connectors.tar`，启动时自动导入（ADR-492）。它们不进 rootfs、不链接进平台主程序，只在员工沙箱里由 `connector_run` 和平台内授权作为独立进程执行（连接器目录只读挂载，ADR-403）。来源地址与 sha256 锁定在 `deploy/connectors/sources.lock`，由 `deploy/connectors/build-connectors.sh` 下载、校验，并把许可证原文（Apache-2.0 另附 NOTICE）放进每个连接器目录（ADR-402）。

| 程序 | 连接器 | 版本 | 许可证 | 来源 | 用途 |
|---|---|---|---|---|---|
| lark-cli | lark（飞书） | 1.0.101（2026-12-11 发布） | MIT | GitHub `larksuite/cli` 官方 Release 的 linux 压缩包（`lark-cli-1.0.101-linux-{amd64,arm64}.tar.gz`），与 Release 的 checksums.txt 核对 | 飞书消息、邮件、日程、审批、文档、任务 |
| dws（DingTalk Workspace CLI） | dingtalk（钉钉） | 1.0.72（2026-12-10 发布） | Apache-2.0（随包附 NOTICE） | GitHub `DingTalk-Real-AI/dingtalk-workspace-cli` 官方 Release 的 linux 压缩包（`dws-linux-{amd64,arm64}.tar.gz`），与 Release 的 checksums.txt 核对 | 钉钉消息、日程、审批、待办、日志、文档 |
| wecom-cli | wecom（企业微信） | 1.3.6（2026-12-14 发布） | MIT | npm 平台包 `@wecom/cli-linux-x64` / `@wecom/cli-linux-arm64` 1.3.6 中的单文件程序（不用 Node 启动器主包；LICENSE 取包内 `package/LICENSE`），与 registry 的 integrity 核对 | 企业微信智能机器人的消息、日程、会议、待办、文档 |
| tmeet | tencent-meeting（腾讯会议） | 1.1.5 | MIT | npm 包 `@tencentcloud/tmeet` 1.1.5 的 `dist/tmeet-Linux-x86_64` / `dist/tmeet-Linux-ARM64` 单文件程序（不用 Node 启动器；LICENSE 取包内 `package/LICENSE`），与 registry 的 integrity 核对；官方技能取同一标签源码归档的 `skills/`（ADR-498，2026-12-21 锁定） | 员工本人的会议、录制、纪要、参会记录 |

版本于 2026-12-16 锁定（第七轮 r7pack，ADR-420）：取当天各官方发布页最新的正式版，不用 beta / 预发布版；三家程序都在真实沙箱（关闭出网）里跑过 `--version` / `--help`，飞书另用 `lark-cli schema` 核对了分类表（命令清单快照 `deploy/testdata/lark-cli-commands.txt`）。三家的包内另带厂商官方技能原文（飞书、钉钉取同一版本标签的官方源码归档里的 `skills/`、`skills/multi/`；企业微信仓库 `WecomTeam/wecom-cli` 没有标签，固定到 1.3.6 的构建提交 `e65c6a0`；sha256 同样锁定在 `sources.lock`，原样放进 `skills/`，许可证与程序相同、随包附带），平台只加 `skills.yaml`（选用哪些）与 `platform-overlay.md`（平台附加说明）（ADR-419）。升级时同时改 `sources.lock` 与本表，重新核对 sha256，并重跑 `deploy/connectors_test.go`、`deploy/connectors_skills_test.go`（分类表、技能、使用总览与包结构检查）。

## 2.2 后端依赖（Go）

### 2.2.1 核心

| 用途 | 模块 | 版本 | 许可证 |
|---|---|---|---|
| PostgreSQL 驱动与连接池 | `github.com/jackc/pgx/v5` | v5.14.1 | MIT |
| PG 错误码常量 | `github.com/jackc/pgerrcode` | v0.0.0-20250907135507-afb5586c32a6 | MIT / PostgreSQL |
| HTTP 路由 | 标准库 `net/http.ServeMux`（Go 1.22+ 的方法与通配符模式） | — | BSD-3 |
| MCP 服务端 | `github.com/modelcontextprotocol/go-sdk`（`go.mod` 要求 Go ≥ 1.25） | v1.9.1 | Apache-2.0（部分旧代码 MIT） |
| CEL | `cel.dev/cel-go` | v0.33.5 | Apache-2.0 |
| JSON Schema 校验 | `github.com/santhosh-tekuri/jsonschema/v6`（开启 `Compiler.AssertFormat()`，`format` 作断言而非注解，第 5.5.2 节） | v6.0.3 | Apache-2.0 |
| 由 Go 类型生成 JSON Schema | `github.com/invopop/jsonschema` | v0.14.0 | MIT |
| YAML（保留注释和键顺序） | `github.com/goccy/go-yaml` | v1.19.2 | MIT |
| YAML（部署与测试断言：读取 compose、workflow、dependabot 配置） | `go.yaml.in/yaml/v3` | v3.0.6 | MIT |
| JSON | 标准库 `encoding/json`（Go 1.27 起底层为 json/v2 实现） | — | BSD-3 |
| Open Workflow 解析与校验 | `github.com/open-workflow-specification/sdk-go/v4`（v4.1.0 发布说明："Support to Open Workflow Specification 1.1.0"；平台采用 Open Workflow 1.1.0） | v4.1.0 | Apache-2.0 |
| 脚本沙箱 | `github.com/dop251/goja`（ES5.1 + 大部分 ES6+，支持 async/await，不支持 ES 模块；无内存上限 API，限制方式见第 11.8 节） | v0.0.0-20261209232028-59046cd90c27 | MIT |
| ULID | `github.com/oklog/ulid/v2` | v2.1.2 | Apache-2.0 |
| UUIDv7 | `github.com/google/uuid`（`NewV7()`） | v1.6.0 | BSD-3 |
| 定时表达式 | `github.com/adhocore/gronx`（gronx 接受 5/6/7 段，平台保存时自行校验恰好 5 段，第 11.6 节） | v1.20.18 | MIT |
| 进程内缓存 | `github.com/maypok86/otter/v2` | v2.4.0 | Apache-2.0 |
| 限流 | `golang.org/x/time/rate` | v0.16.0 | BSD-3 |
| 文本编码与 Unicode 规范化（GBK 文本提取、字符串归一化） | `golang.org/x/text` | v0.45.0 | BSD-3 |
| 配置 | `github.com/knadh/koanf/v2` | v2.4.1 | MIT |
| 命令行 | `github.com/spf13/cobra` | v1.10.2 | Apache-2.0 |
| 终端密码输入（不回显；`zeokeel init`、`user reset-password` 等交互输入密码） | `golang.org/x/term` | v0.49.0 | BSD-3 |
| 日志 | 标准库 `log/slog`（JSON 输出） | — | BSD-3 |

### 2.2.2 身份与安全

| 用途 | 模块 | 版本 | 许可证 |
|---|---|---|---|
| OAuth 2.1 / OIDC 授权服务器 | `github.com/zitadel/oidc/v3`（`pkg/op`；`go.mod` 要求 Go ≥ 1.26。不提供 RFC 8707、CIMD 拉取、DCR、刷新令牌族重用检测、对机密客户端强制 PKCE，由平台自研，见第 9.3 节） | v3.57.1 | Apache-2.0 |
| 对接上游 OIDC（单点登录） | `github.com/coreos/go-oidc/v3` | v3.22.0 | Apache-2.0 |
| JWT / JWK（private_key_jwt 断言、jwks_uri） | `github.com/go-jose/go-jose/v4` | v4.1.9 | Apache-2.0 |
| OAuth 2.0 客户端（上游 OIDC 登录） | `golang.org/x/oauth2` | v0.38.0 | BSD-3 |
| WebAuthn | `github.com/go-webauthn/webauthn` | v0.18.2 | BSD-3 |
| TOTP | `github.com/pquerna/otp` | v1.5.0 | Apache-2.0 |
| LDAP | `github.com/go-ldap/ldap/v3` | v3.4.15 | MIT |
| BER 编码（LDAP 过滤器转义） | `github.com/go-asn1-ber/asn1-ber` | v1.5.8 | MIT |
| zstd 压缩（应用导出包 `.zeokeel.tar.zst`，第 15.2 节） | `github.com/klauspost/compress` | v1.21.0 | BSD-3 |
| 密码哈希 | `golang.org/x/crypto/argon2` | v0.62.0 | BSD-3 |
| 加密 | 标准库 `crypto/aes` + `crypto/cipher`（AES-256-GCM） | — | BSD-3 |
| HTML 清洗（富文本） | `github.com/microcosm-cc/bluemonday` | v1.0.27 | BSD-3 |
| 文件类型识别 | `github.com/gabriel-vasile/mimetype` | v1.4.17 | MIT |

### 2.2.3 功能模块

| 用途 | 模块 | 版本 | 许可证 |
|---|---|---|---|
| S3 兼容存储 | `github.com/aws/aws-sdk-go-v2` + `service/s3` | v1.51.4 + v1.119.5 | Apache-2.0 |
| XLSX 导入导出 | `github.com/xuri/excelize/v2` | v2.11.1 | BSD-3 |
| 邮件 | `github.com/wneessen/go-mail` | v0.8.2 | MIT |
| PDF 文本提取 | `github.com/ledongthuc/pdf` | v0.0.0-20261209143936-5d80f2d4399e | BSD-3 |
| DOCX / XLSX / PPTX 文本提取 | 自研：标准库 `archive/zip` + `encoding/xml` | — | — |
| 中文分词 | `github.com/go-ego/gse`，**以 `-tags ne` 构建**（不内嵌 gse 自带词典），加载随平台分发的 jieba 词典 `dict.txt`（来自 fxsjy/jieba，MIT） | v1.3.4 | Apache-2.0 |
| Linux 系统调用（用户隔离运行时：`clone`/`unshare`/`mount`/`pivot_root`/`setns`、uid/gid 映射、`capset`、cgroup v2 写入；个人助理的 Landlock、seccomp-bpf 过滤器装载、`openat2` 安全路径解析，第 21.9 节、ADR-177；见第 16.7 节、ADR-148） | `golang.org/x/sys/unix` | v0.51.0 | BSD-3 |
| WebSocket 服务端/客户端（浏览器插件 BrowserBridge，第 20.6.5 节；`golang.org/x/net/websocket`） | `golang.org/x/net` | v0.65.0 | BSD-3 |

**关于 `golang.org/x/net` 的登记（ADR-168）：** 该模块此前已在 `go.mod` 中以 `// indirect` 出现，BrowserBridge 直接 import `golang.org/x/net/websocket` 后成为直接依赖，登记于此（v0.65.0，BSD-3）；不新增模块，仅提升为直接依赖。

**关于 `golang.org/x/sys` 的登记（ADR-148）：** 该模块此前已在 `go.mod` 中以 `// indirect` 出现（其他依赖的传递依赖），没有任何代码直接 import。引入用户隔离运行时（第 20.2 节）后成为**直接依赖**，故登记于此。沙箱功能默认启用，`internal/sandbox` 随本体二进制链接；不再有 `runtime.enabled` 开关；不支持沙箱的宿主由启动自检自动降级（第 15.3.3 节）。许可证 BSD-3 已在第 2.5 节允许的集合内。

**中文分词的说明：** gse 内嵌的词典部分来自 jieba，部分来自 nlp_corpus 生成的语料（许可证不明），日文词典声明 "商用和拷贝请注明来源和版权"；因此以 `-tags ne` 禁用内嵌词典，只加载来源明确的 jieba `dict.txt`（MIT）（第 19 章 Q4）。gojieba 需要 cgo，不符合 `CGO_ENABLED=0` 的要求。

### 2.2.4 可观测性

| 用途 | 模块 | 版本 | 许可证 |
|---|---|---|---|
| 链路追踪 | `go.opentelemetry.io/otel` | v1.48.0 | Apache-2.0 |
| 追踪 SDK（`TracerProvider`、按 `observability.trace_sample_ratio` 采样） | `go.opentelemetry.io/otel/sdk` | v1.48.0 | Apache-2.0 |
| OTLP 追踪导出（HTTP/protobuf，`observability.otlp_endpoint` 非空时启用） | `go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp` | v1.48.0（2026-12-11 于 proxy.golang.org 核实） | Apache-2.0 |
| HTTP 埋点 | `go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp` | v0.73.0 | Apache-2.0 |
| pgx 埋点 | `github.com/exaring/otelpgx` | v0.14.0 | Apache-2.0 |
| 指标 | `github.com/prometheus/client_golang` | v1.25.0 | Apache-2.0 |

### 2.2.5 测试与工具

| 用途 | 模块 | 版本 | 许可证 |
|---|---|---|---|
| 断言 | `github.com/stretchr/testify` | v1.12.1 | MIT |
| 真实 PG 集成测试 | `github.com/testcontainers/testcontainers-go` + `modules/postgres` | v0.45.0 | MIT |
| 并发与时间测试 | 标准库 `testing/synctest` | — | BSD-3 |
| 许可证扫描 | `github.com/google/go-licenses/v2` | v2.0.1 | Apache-2.0 |
| 静态检查 | `go vet`、`staticcheck`（版本在 CI 配置中固定） | — | — |
| 性能测试（CI 夜间任务） | `k6`（外部程序，由 `grafana/setup-k6-action` 安装并以 `k6-version` 固定；不进 `go.mod`、不链接、不分发，不受第 2.5 节依赖许可证规则约束） | 2.4.0 | AGPL-3.0 |

## 2.3 前端依赖

| 用途 | 包 | 版本 | 许可证 |
|---|---|---|---|
| 框架 | `react`、`react-dom` | 19.3.1 | MIT |
| 编译优化（React Compiler） | `babel-plugin-react-compiler` | 1.0.0 | MIT |
| React Compiler 的 Babel 接入（Rolldown 插件） | `@rolldown/plugin-babel` | 0.3.2 | MIT |
| Babel 核心（`@rolldown/plugin-babel` 的 peer 依赖） | `@babel/core` | 8.1.9 | MIT |
| 语言 | `typescript` | 7.1.2（Go 原生编译器） | Apache-2.0 |
| 构建 | `vite` | 8.4.6（默认使用 Rolldown 打包） | MIT |
| React 插件 | `@vitejs/plugin-react` | 6.4.0 | MIT |
| 组件库 | `antd`（默认 CSS-in-JS，见 2.3.2） | 6.7.5 | MIT |
| 图标 | `@ant-design/icons` | 6.3.4 | MIT |
| 移动端组件 | `antd-mobile` | 5.43.0 | MIT |
| 表单渲染（JSON Forms） | `@jsonforms/core`、`@jsonforms/react` | 3.9.0 | MIT |
| JSON Schema 校验（2020-12） | `ajv`（使用 `ajv/dist/2020`） | 8.21.0 | MIT |
| JSON Schema `format` 断言 | `ajv-formats`（与后端 `AssertFormat()` 一致，第 5.5.2 节） | 3.0.1 | MIT |
| CEL | `@marcbachmann/cel-js` | 8.0.1 | MIT |
| 服务端状态 | `@tanstack/react-query` | 5.109.0 | MIT |
| 表格 | `@tanstack/react-table` | 9.3.8 | MIT |
| 路由 | `react-router` | 8.5.5 | MIT |
| 本地状态 | `zustand` | 5.1.1 | MIT |
| 流程设计器 | `@xyflow/react` | 13.1.0 | MIT |
| 代码编辑器 | `monaco-editor` | 0.58.0 | MIT |
| YAML 编辑支持 | `monaco-yaml` | 5.5.1 | MIT |
| 图表 | `echarts` | 6.1.0 | Apache-2.0 |
| 助理回答中的流程图（Mermaid，仅动态 `import()` 懒加载，ADR-334） | `mermaid` | 13.0.0（依赖树不再引入 EPL-2.0 / GPL-3.0 的 `elkjs`） | MIT |
| 助理回答中的数学公式（输出 MathML，仅动态 `import()` 懒加载，ADR-334） | `katex` | 0.19.5（通过 pnpm override 统一 mermaid 与直接依赖；dompurify 亦通过 override 固定安全版本） | MIT |
| 国际化 | `i18next`、`react-i18next` | 27.2.17、18.0.5 | MIT |
| AI 对话界面（P1） | `@assistant-ui/react` | 0.16.1 | MIT |
| 类型生成 | `json-schema-to-typescript` | 18.2.0 | MIT |
| 单元测试 | `vitest` | 5.1.2 | MIT |
| 端到端测试 | `@playwright/test` | 1.66.1 | Apache-2.0 |
| 代码检查与格式化 | `@biomejs/biome` | 2.6.12 | MIT / Apache-2.0 |
| 任务编排 | `turbo` | 2.11.18 | MIT |
| 类型声明 | `@types/react`、`@types/react-dom`、`@types/node` | 19.3.4、19.3.0、26.6.12 | MIT |
| 日期（antd 日期控件的依赖，显式声明） | `dayjs` | 1.11.23 | MIT |
| YAML（运行时：可视化设计器以 YAML Document 回写并保留注释与顺序；开发：一致性测试读取用例） | `yaml` | 2.9.1 | ISC |

- 以上 npm 版本于 2026-12-10 通过 `https://registry.npmjs.org/<包名>/latest` 核实。
- **v2（2026-12-11）不新增任何前后端依赖：** 资源 diff 使用 `monaco-editor` 自带的 DiffEditor；对象关系图与流程图预览复用 `@xyflow/react`；工作台与模板卡片、设计系统基于 `antd` 6 的主题 token（第 12.10 节，`ConfigProvider` + CSS 变量，不引入 `tailwindcss`、`styled-components` 等）；颜色对比度计算、示例数据生成器（第 6.20.5 节）、拼音以外的应用 key 建议均自研（应用 key 不从中文自动转写拼音，由用户填写或 AI 建议）。系统字体栈，不打包字体文件（第 12.10.2 节）。

### 2.3.1 前端不采用的包

| 包 | 原因 |
|---|---|
| `@ant-design/pro-components` | 稳定版只支持 antd 4/5；支持 antd 6 的版本仍是 beta |
| `@formily/*` | 2025-05 后无发布（最后版本 `@formily/core` 2.3.7）；antd 适配包 `@formily/antd-v5` 的 peer 依赖为 `antd ^5.13`，不支持 antd 6 |
| `@great-expectations/jsonforms-antd-renderers` | 只支持 antd 5 / React 18；JSON Forms 的 antd 6 渲染器自研（第 12.3.3 节） |
| `@monaco-editor/react` | 稳定版停在 2025-02；直接使用 `monaco-editor` |
| `@tarojs/taro` | 依赖 React 18 类型，与 React 19 不匹配；小程序不在规划范围内 |
| `openapi-typescript` | 声明只支持 TypeScript 5；我们从 JSON Schema 生成类型，不需要它 |
| eslint + prettier | 用 Biome 一个工具替代 |

### 2.3.2 构建配置要点

**React Compiler。** `@vitejs/plugin-react` 6 不再提供 `babel` 选项；React Compiler 通过 `@rolldown/plugin-babel` 接入，预设由 `@vitejs/plugin-react` 导出的 `reactCompilerPreset()` 提供。`vite.config.ts` 必须为：

```ts
import react, { reactCompilerPreset } from '@vitejs/plugin-react'
import babel from '@rolldown/plugin-babel'

export default defineConfig({
  plugins: [react(), babel({ presets: [reactCompilerPreset()] })],
})
```

- `babel-plugin-react-compiler`、`@rolldown/plugin-babel`、`@babel/core` 均为 `devDependencies`。
- **禁止**使用实验性的 `react({ compiler: true })`（需要 `oxc-transform-react`，未列入本章）。

**antd 样式与 CSP。** antd 6 使用默认的 CSS-in-JS（运行时插入 `<style>`），不开启 `zeroRuntime`，不预生成主题 CSS，不使用 nonce。因此主站 CSP 为 `style-src 'self' 'unsafe-inline'`（第 16.2 节）；`script-src` 仍不允许内联。

## 2.4 后端不采用的依赖

| 依赖 | 原因 |
|---|---|
| `github.com/ory/fosite` | 2024-12 后无发布，2025-07 后无提交 |
| `github.com/google/cel-go` | 模块已迁移到 `cel.dev/cel-go` |
| `github.com/riverqueue/river` | MPL-2.0；CI 只测到 PG 18。任务队列自研（第 11 章） |
| `github.com/sqlc-dev/sqlc` | 发布版的 SQL 解析器停留在 PG 17，PG 18/19 语法支持未发布 |
| OPA、Cedar | 见 ADR-007 |
| `github.com/robfig/cron/v3` | 2021 年后无维护 |
| `github.com/hashicorp/golang-lru/v2` | 2023 年后无发布；用 otter 替代 |
| `github.com/fumiama/go-docx` | AGPL-3.0 |
| `github.com/yanyiwu/gojieba` | 需要 cgo |
| `k8s.io/apimachinery` | 只借鉴 KRM 约定，不引入 Kubernetes 依赖树 |
| Redis、Kafka、NATS、Temporal、MinIO 服务端、Vault | 运行时只依赖 PostgreSQL |

## 2.5 许可证策略

| 类别 | 许可证 | 规则 |
|---|---|---|
| 允许 | MIT、BSD-2/3、Apache-2.0、ISC、PostgreSQL、Zlib、0BSD、Unlicense、LicenseRef-MIT-Lucent、LicenseRef-scancode-google-patent-license-golang（`golang.org/x/crypto`、`golang.org/x/net` 附带的 Go 官方专利许可） | 直接使用 |
| 有条件允许 | MPL-2.0；CC-BY-4.0（仅数据文件） | 只允许不修改地使用；每次引入需在 ADR 中登记。当前：`lightningcss`（MPL-2.0，vite 8 的构建时依赖）、`caniuse-lite`（CC-BY-4.0，构建时数据），均不进入发布产物（ADR-015）；登记在 `web/license-allowlist.json` |
| 禁止 | GPL、LGPL、AGPL、SSPL、BSL、RSAL、Commons Clause、"非商用" 类 | CI 检测到即失败 |
| 未知 | 无 LICENSE 或无法识别 | CI 失败，人工审核后登记到白名单 |

- 后端：`go-licenses check ./... --allowed_licenses=MIT,BSD-2-Clause,BSD-3-Clause,Apache-2.0,ISC,PostgreSQL,Zlib,0BSD,Unlicense,LicenseRef-MIT-Lucent,LicenseRef-scancode-google-patent-license-golang`。
- 前端：构建脚本读取 pnpm 锁文件，检查每个包的 `license` 字段。
- 发布包中附带 `THIRD_PARTY_NOTICES`（自动生成），包含 jieba 词典的版权声明。
- 只在 CI 中作为独立程序运行、不链接、不分发的工具（如 k6）不受本节规则约束，但必须在本章登记版本与许可证（ADR-018）。

## 2.6 代码规范

| 项目 | 规定 |
|---|---|
| Go 格式 | `gofmt`；导入分组：标准库 / 第三方 / 本项目 |
| Go 错误 | 用 `fmt.Errorf("…: %w", err)` 包装；对外错误统一转换为第 10 章的错误结构；禁止 panic 跨越包边界 |
| Go 上下文 | 所有 I/O 函数第一个参数为 `context.Context` |
| Go 并发 | 禁止裸 `go func()`，使用带取消和错误收集的封装（`internal/run`，第 6 层共享包，见第 3.3 节） |
| SQL | 平台库查询写在 `internal/store/*.sql`，由手写的仓储函数加载执行；禁止在业务代码中拼接 SQL；业务表的 SQL 只能由第 7 章查询编译器和第 6 章 DDL 生成器生成 |
| TypeScript | `strict: true`；禁止 `any`（Biome 规则） |
| 前端请求 | 只能通过 `@zeokeel/api-client` 调用能力（第 10 章）；Biome 规则禁止直接使用 `fetch` |
| 提交信息 | Conventional Commits |
| 分支 | 主干开发；`main` 受保护，合并需要 CI 通过和一人评审 |

## 2.7 版本升级策略

| 类型 | 规则 |
|---|---|
| Go | 新大版本发布后 3 个月内升级；只支持最近两个大版本 |
| PostgreSQL | 每个平台大版本声明支持的 PG 范围。新 PG 大版本发布后 6 个月内完成兼容测试。最低版本只在平台大版本升级时提高 |
| 依赖小版本、补丁版本 | 每周由 Dependabot 自动提 PR（`.github/dependabot.yml`；小版本/补丁按生态分组，大版本单独 PR），CI 通过后合并 |
| 依赖大版本 | 单独的 PR，需要评审；涉及 DSL 内嵌标准（JSON Schema、CEL、Open Workflow、JSON Forms）的升级按第 5.2 节处理 |
| 安全漏洞 | `govulncheck` 和 `pnpm audit` 每次 push/PR 与每日运行；GitHub 原生 Secret scanning + push protection、Dependabot alerts / security updates、Dependency Review（PR 新增依赖的高危漏洞与许可证）、CodeQL（Go / JS/TS / Actions 工作流，ADR-559）；高危漏洞 7 天内修复 |
| 依赖自动更新范围 | 通过 Dependabot 更新 Go 模块、`web` 与 `test/e2e/playwright` 的 npm 依赖、GitHub Actions；Docker 基础镜像与 Go/Node 运行时版本受第 2 章版本表和 `tools/versioncheck` 约束，更新时必须同步本章，故不自动提 PR |
| 本章更新 | 依赖版本变化时同步更新本章表格，与锁文件保持一致；CI 校验二者一致 |
