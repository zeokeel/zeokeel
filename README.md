# ZeoKeel（zeokeel）

> **按你的流程长出来的系统。** 懂业务就够了。说清你想要什么，剩下的交给内置 AI。

员工只需要懂业务：像跟同事交代工作一样说出想要的系统，表单、审批、报表、权限、数据结构由内置 AI 搭好，逐项确认即可。应用贴合企业现有的流程，而不是让企业去适应一套现成软件。

**ZeoKeel** 是一个**企业内部署、MIT 协议开源**的业务应用平台，以单一 `docker-compose.yaml` + 三个容器镜像交付。用一份声明式 DSL 定义业务应用（如 CRM、OA），平台负责建库建表、业务规则、权限、界面，并把每个功能同时以 HTTP 接口和 MCP 工具暴露，让 Claude、Cursor 等 Agent 能像人一样使用业务系统。

品牌（名称、logo/图标、界面品牌文案、发件人/TOTP 显示名）集中在 [`brands/`](brands/README.md)：每个品牌一个目录（官方品牌 `brands/official/`，目录内只保留 `brand.json`、`logo.svg`、`logo-dark.svg`），所有派生产物在 CMake 配置/编译期生成、不入库；OEM / 白标只需切换品牌目录并重新构建，开发与自定义方式见 [brands/README.md](brands/README.md)。

三条核心原则（规格第 1.1 节）：

1. **DSL 即应用。** 数据模型、业务规则、权限、界面、MCP 暴露全部由一份 DSL 定义。DSL 由公开标准组合而成：Kubernetes 资源模型、JSON Schema 2020-12、CEL、Open Workflow 1.1.0、CloudEvents 1.0.2、JSON Forms。
2. **数据库是唯一事实来源。** DSL、版本、流程、审计都存在 PostgreSQL 中；附件内容存在本地磁盘或 S3。
3. **MCP 原生。** 每个功能都是一个能力，同时以 MCP 工具和 HTTP 接口暴露；平台前端只调用这些能力，界面能做的事 Agent 都能做。

主要特性：

- 在线修改应用结构，迁移引擎保证业务不停机（扩展-切换-收缩、回填、回收站、漂移检测）；
- 功能权限、数据范围、字段权限、动作条件，查询编译器注入 + PostgreSQL 行级安全兜底；
- 状态机、审批（顺序、会签、或签、条件分支）、自动化流程、定时任务、沙箱脚本；
- OAuth 2.1（PKCE、CIMD、服务账号）、渐进式工具披露、应用逐阶段开放 MCP、高风险操作由本人在确认页确认；
- 内置 CRM 与 OA 模板；可选的 AI 配置助手（不绑定任何大模型）。

## 架构

单个 Go 进程 + PostgreSQL 19，队列、事件、缓存失效、定时、锁全部用 PostgreSQL 实现（规格第 3 章、ADR-001）：

```
         浏览器（Web / H5）                 MCP 客户端（Claude、Cursor、企业 Agent）
              │ HTTPS + 会话 Cookie                │ HTTPS + Bearer token（MCP 2026-07-28）
┌─────────────▼────────────────────────────────────▼──────────────────────────────┐
│ zeokeel 进程                                                                      │
│   web（前端、确认页）   httpapi（/api/call）   mcpserver（/mcp/...）   oauth / auth  │
│                               └──────────┬──────────┘                            │
│                         registry：能力注册表 + 调用管道                              │
│            （暴露判定 → scope → 校验 → 授权 → 限流 → 确认闸门 → 执行 → 审计）            │
│                                          │                                       │
│   data（查询与写入） authz（权限） workflow（流程、审批、队列） schema（DSL 与迁移）     │
│   platform（用户、组织、应用、设置） files / search（附件、全文检索）                  │
│                                          │                                       │
│                  snapshot（编译后的应用快照）   expr（CEL）                          │
│                  store（连接池、事务、数据库角色）                                    │
│   worker：任务队列、定时器、outbox 投递、回填、清理、组织同步（同一进程）                  │
└──────────────────────────────────────────┼───────────────────────────────────────┘
                                           │
                PostgreSQL 19（platform + 每个应用的 app_<key>* schema）     附件：本地磁盘 / S3
```

技术栈：Go 1.27、PostgreSQL 19、React + antd 6（前端内嵌在本体程序中）。容器交付为 `caddy` → `zeokeel` → `postgres` 三个服务；沙箱（助理电脑）在 `zeokeel` 容器内执行，`sandbox.img` 内置在本体镜像中、启动时只读 loop 挂载。详见 [`docs/spec/02-tech-baseline.md`](docs/spec/02-tech-baseline.md) 与 [`docs/spec/03-architecture.md`](docs/spec/03-architecture.md)。

## 快速开始

唯一部署方式：**下载 Release 里的 `docker-compose.yaml`，`docker compose up -d`**。完整步骤见 [安装与部署](docs/user/install.md)。

```bash
mkdir zeokeel && cd zeokeel
curl -fsSLO https://github.com/zeokeel/zeokeel/releases/download/v1.0.1/docker-compose.yaml
docker compose up -d
```

- 需要 Linux amd64、Docker Compose v2、cgroup v2、user namespace、宿主 loop 模块/设备访问权限（启动代码会在 `/dev/loop-control` 缺失时自建节点；loop 不可用时平台仍可启动但沙箱自动降级），以及可访问 GHCR 与 Docker Hub（或内网镜像）；不支持 macOS / Windows Docker Desktop 运行沙箱。
- compose 固定三个镜像：`ghcr.io/zeokeel/zeokeel:v1.0.1`（本体 + 内置 sandbox.img；GHCR 包需为 Public，组织管理员可在 Packages → zeokeel → Settings 设置，或用户先 `docker login ghcr.io`）、`postgres:19.0`、`caddy:2.11.9-alpine`。Release 只发布 compose 文件，不发布其他交付物；完全离线环境需自行同步三个镜像。
- 首次启动自动生成密钥、初始化数据库、渲染配置；管理员 `admin`，初始密码在首次启动日志和 `./data/secrets/platform_admin_password`。默认访问 `http://localhost`；正式环境只改 compose 内 `x-site-url` 一行（Caddy 自动 HTTPS）。
- 首次使用前在 "平台管理 → AI 模型" 配置模型。助理电脑（沙箱）默认启用：启动代码自动完成 cgroup 委派，并把镜像内 `/app/sandbox.img` 只读 loop 挂载到 `/run/zeokeel/sandbox/<sha256>` 作为沙箱 lowerdir；不落宿主机、不解压 rootfs 碎文件。宿主不支持时自动降级并打印原因。可用 `docker compose exec zeokeel zeokeel runtime doctor`（能力探测）与 `docker compose exec zeokeel zeokeel runtime selftest`（真实沙箱执行 python3/node）自检。
- 升级：`docker compose pull && docker compose up -d`（自动执行 `zeokeel upgrade`，并挂载新镜像里的 sandbox.img）。备份：`docker compose down` 后复制 `./data`，KEK 必须离线另存；重置：`docker compose down && rm -rf ./data`。
- 用首个平台管理员登录后，在 "平台管理 → 应用" 中从 `crm` 或 `oa` 模板新建应用。
- 让 Agent 接入：在 MCP 客户端中添加远程服务器 `https://<host>/mcp/apps/<应用 key>`，按提示完成 OAuth 授权（见 [接入 MCP 客户端](docs/user/ai/mcp-clients.md)）。

## 文档

| 文档 | 读者 |
|---|---|
| [用户文档目录](docs/user/README.md) | 全部 |
| [安装与部署](docs/user/install.md) | 平台管理员 |
| [管理员手册](docs/user/admin.md) | 平台管理员、审计员 |
| [应用搭建（DSL 入门）](docs/user/app/dsl-basics.md) | 应用管理员、实施人员 |
| [业务用户手册](docs/user/business-user.md) | 业务用户 |
| [接入 AI](docs/user/ai/mcp-clients.md) | Agent 使用者 |
| [开发者参考](docs/user/dev/capabilities.md) | 集成开发者 |
| [技术规范](docs/spec/00-README.md) | 开发人员（唯一权威） |

## 开发

```bash
cmake -S . -B build                         # 配置并生成品牌数据/资源
cmake --build build -j --target test-short  # 单元测试
cmake --build build -j --target test        # Go 测试分片 + 前端 + 扩展并发（含 PostgreSQL 19 集成测试，需要 docker）
cmake --build build -j --target check-go    # gofmt + vet + archcheck + speccheck + staticcheck
cmake --build build -j --target zeokeel     # 前后端并行编译，生成 bin/zeokeel
```

所有编译/测试统一由 CMake 驱动（`CMakeLists.txt` 与 `cmake/`）；`Makefile` 仅保留为兼容薄包装。开发约定见 [`CLAUDE.md`](CLAUDE.md)；规格 `docs/spec/` 是唯一权威。

## 许可证

[MIT](LICENSE) © 2026 The zeokeel Authors
