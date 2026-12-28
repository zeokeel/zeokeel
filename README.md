# ZeoKeel

> **按你的流程长出来的系统。** 懂业务就够了。说清你想要什么，剩下的交给内置 AI。

ZeoKeel 是一个**企业自己部署、MIT 协议开源**的平台，由两部分组成：

- **个人助理**：每个员工一个专属、持久的 AI 同事。它以员工本人的身份、在员工有权限的应用里办事，可以查数据、填表单、走审批、跑定时任务、在自己的 Linux 沙箱里写脚本处理文件，也可以经浏览器插件在员工允许的网站上操作。
- **应用平台**：CRM、OA、项目、HR 这类业务系统都是平台上的应用。一个应用由一份声明式 DSL 完整定义：数据模型、业务规则、权限、界面、对外的工具。员工用自然语言描述需求，内置的构建助手生成 DSL 修改，检查器校验、平台生成迁移计划，人确认后发布。

两部分共用同一套能力：界面上能做的每件事，都是一个同时以 HTTP 接口和 MCP 工具提供的能力。人点按钮、个人助理办事、外部 Agent（Claude、Cursor、企业自己的 Agent）调用，走的是同一条路径、受同一套权限约束、留同一份审计。

官网源码在 [`website/`](website/README.md)（Hugo，Cloudflare Pages 发布）。

## 设计理念

ZeoKeel 想解决的问题很具体：企业希望让 AI 真正读写业务数据、替人办事，但现有系统没有为 AI 设计细粒度的访问控制和审计；把数据库直接暴露给大模型，模型不懂业务语义，还会绕过审批和状态流转；传统低代码与 SaaS 定制依赖实施人员，又满足不了数据不出内网。由此有下面这些取舍：

1. **DSL 就是应用。** 对象、字段、规则、权限、界面、工具都写在一份 DSL 里，平台是这份 DSL 的运行时。DSL 由公开标准组合而成（Kubernetes 资源模型、JSON Schema 2020-12、CEL、Open Workflow 1.1.0、CloudEvents 1.0.2、JSON Forms），可以校验、预演、对比、回滚，也能翻译成人话给业务人员确认。
2. **AI 生成配置，不生成代码。** 构建助手只改 DSL。生成的修改先过检查器：检查器按编译器的标准设计，目标是 "过了检查就能运行"，引用、类型、表达式、权限、流程参数、能力参数在保存时就检查，一次报出全部问题，并给出所在资源、行号、可选值与修改建议。之后平台生成迁移计划，由人确认发布。
3. **数据库是唯一的事实来源。** DSL 的每个版本、流程实例、审计都存在 PostgreSQL 里；一个应用对应一组独立的 schema，字段是真实的列。改应用结构时迁移引擎按 "扩展—切换—收缩" 执行，业务不停。
4. **MCP 原生，一条写入路径。** 每个功能只定义一次，注册为能力；界面不调用任何私有接口，所以 "界面能做的，Agent 都能做"。界面、MCP、脚本、自动化的写操作都经过同一条管道（校验 → 授权 → 限流 → 确认 → 执行 → 审计），规则和权限只实现一次，绕不过去。
5. **权限在数据层执行，不靠提示词。** 功能权限、数据范围、字段权限、动作条件由查询编译器注入，再由 PostgreSQL 行级安全兜底。助理的权限永远不超过员工本人此刻的权限，不存在 "助理专用角色"。
6. **业务动作优先于增删改。** 模型调用 `opportunity_win`（赢单）这样的业务动作，而不是直接把 `stage` 字段改成 "已赢单"；状态字段只能经状态机流转修改，流转的条件、审批和副作用都由平台保证。
7. **硬规则加软逻辑。** 合规、资金、权限用确定的规则；需要判断力的事交给 Agent，在规则划定的边界内做。高风险操作一定由本人在确认页确认，任何助理和自动化都不能代为完成。
8. **最少外部依赖，不绑定模型。** 运行时只依赖 PostgreSQL（附件可选 S3）；队列、事件、定时、锁都用 PostgreSQL 实现。模型由管理员配置，不绑定任何厂商；所有依赖都是 MIT 兼容的宽松协议。

## 个人助理

- **工作台**：员工默认首页。中间是与助理的对话和任务，旁边是全部应用；员工随时可以自己点开应用操作，也可以把事交给助理。
- **任务与定时任务**：多个任务并行执行，可以暂停、重试、停止；定时任务按时间或业务事件触发。
- **助理电脑**：每个会话一个隔离的 Linux 沙箱（终端与文件，能访问网络），用户的文件跨会话保留在工作区，系统层随会话销毁。
- **浏览器插件**（Chrome / Edge）：助理在员工浏览器的专用标签组里读取网页、执行操作；每个网站首次使用、每次提交数据都会先问员工。
- **人设、记忆与技能**：Markdown 写的人设与工作守则、私有记忆、可复用的技能；连接器与员工自己的 MCP 连接经授权后才可用。
- **审计与隐私**：对话和记忆只有本人可见；行为全部审计，管理员只看到行为，看不到内容。

使用说明见 [个人助理使用说明](docs/user/ai/personal-assistant.md)。

## 应用平台

- **说需求就能改应用**：构建助手按需求生成 DSL 修改，逐项给出变更说明；大应用（1–5 MB 的 DSL）支持按资源读取、按路径修改、查引用与改名，检查只重查受影响的资源。
- **在线修改结构**：迁移引擎处理加字段、改类型、改名等变化，含回填、回收站与漂移检测，发布前可在临时 schema 中预演。
- **业务逻辑**：校验、计算字段、状态机、审批（顺序、会签、或签、条件分支）、自动化流程、定时任务、沙箱脚本。
- **界面由 DSL 渲染**：表格、看板、日历、甘特、树、透视表、仪表盘、表单、打印模板，PC 与移动端 H5。
- **对接 Agent**：OAuth 2.1（PKCE、服务账号）、渐进式工具披露、应用逐阶段开放 MCP；在 MCP 客户端添加 `https://<host>/mcp/apps/<应用 key>` 即可使用（见 [接入 MCP 客户端](docs/user/ai/mcp-clients.md)）。
- **内置模板**：CRM、OA 等，可直接新建再按需修改。

## 架构

单个 Go 进程 + PostgreSQL 19，队列、事件、缓存失效、定时、锁都用 PostgreSQL 实现（规格第 3 章）：

```
         浏览器（Web / H5、插件）            MCP 客户端（Claude、Cursor、企业 Agent）
              │ HTTPS + 会话 Cookie                │ HTTPS + Bearer token
┌─────────────▼────────────────────────────────────▼──────────────────────────────┐
│ zeokeel 进程                                                                      │
│   web（前端、确认页）   httpapi（/api/call）   mcpserver（/mcp/...）   oauth / auth  │
│                               └──────────┬──────────┘                            │
│                         registry：能力注册表 + 调用管道                              │
│            （暴露判定 → scope → 校验 → 授权 → 限流 → 确认闸门 → 执行 → 审计）            │
│                                          │                                       │
│   agent（个人助理、构建助手、沙箱运行时）   data（查询与写入）   authz（权限）            │
│   workflow（流程、审批、队列）   schema（DSL、检查器与迁移）   platform（用户、组织、设置） │
│                                          │                                       │
│                  snapshot（编译后的应用快照）   expr（CEL）   store（连接池、事务）     │
│   worker：任务队列、定时器、outbox 投递、回填、清理、组织同步（同一进程）                  │
└──────────────────────────────────────────┼───────────────────────────────────────┘
                                           │
                PostgreSQL 19（platform + 每个应用的 app_<key>* schema）     附件：本地磁盘 / S3
```

技术栈：Go 1.27、PostgreSQL 19、React + antd 6（前端内嵌在本体程序中）。交付为 `caddy` → `zeokeel` → `postgres` 三个容器；助理电脑（沙箱）在 `zeokeel` 容器内运行，`sandbox.img` 内置在本体镜像中。详见 [技术基线](docs/spec/02-tech-baseline.md) 与 [架构](docs/spec/03-architecture.md)。

## 快速开始

唯一部署方式：下载 Release 里的 `docker-compose.yaml`，`docker compose up -d`。完整步骤见 [安装与部署](docs/user/install.md)。

```bash
mkdir zeokeel && cd zeokeel
curl -fsSLO https://github.com/zeokeel/zeokeel/releases/latest/download/docker-compose.yaml
docker compose up -d
```

- 需要 Linux amd64、内核 ≥ 5.11（推荐 6.1 及以上）、Docker Engine ≥ 20.10、Docker Compose ≥ v2.23.1、cgroup v2、user namespace 与 loop 设备（沙箱用；不满足时平台照常启动，沙箱自动降级并打印原因），以及能访问 GHCR 与 Docker Hub（或内网镜像）。
- 首次启动自动生成密钥、初始化数据库；管理员 `admin` 的初始密码在首次启动日志和 `./data/secrets/platform_admin_password`。默认访问 `http://localhost`，正式环境只改 compose 里的 `x-site-url` 一行（Caddy 自动 HTTPS）。
- 首次使用前在 "平台管理 → AI 模型" 配置模型；在 "平台管理 → 应用" 从模板新建应用。
- 升级：`docker compose pull && docker compose up -d`。备份：`docker compose down` 后复制 `./data`，KEK 离线另存。

## 推荐配置

| 档位 | CPU | 内存 | 硬盘 | 默认同时执行的助理任务 | 一般使用的员工数（高峰约 12% 同时在办） | 重度使用的员工数（高峰约 1/3 同时在办） |
|---|---|---|---|---|---|---|
| 体验 | 4 核 | 4 GB | 200 GB | 约 3 个 | 25 人以内 | 10 人以内 |
| 小团队 | 4 核 | 8 GB | 250 GB | 约 6 个 | 50 人以内 | 20 人以内 |
| 部门 | 8 核 | 16 GB | 500 GB | 约 12 个 | 100 人以内 | 35 人以内 |
| 小型企业 | 16 核 | 32 GB | 1 TB | 约 25 个 | 200 人以内 | 75 人以内 |
| 中型企业 | 32 核 | 64 GB | 2 TB | 约 50 个 | 400 人以内 | 150 人以内 |
| 大型企业 | 64 核 | 128 GB | 4 TB | 约 100 个 | 850 人以内 | 300 人以内 |

一般使用按高峰时约 12% 的员工同时让助理办事估算，重度使用按约 1/3；同时执行的助理任务默认取内存（GB）× 80%，超出的排队。任务等模型回复时几乎不占内存，实际内存有富余时可以把同时执行数调大。估算方法、硬盘与数据库内存设置见 [安装与部署](docs/user/install.md#推荐配置)，上线后的实测方法见 [管理员手册](docs/user/admin.md#评估同时执行数)。这些档位是规划估算，还没有在每一档硬件上做压测。

## 文档

| 文档 | 读者 |
|---|---|
| [用户文档目录](docs/user/README.md) | 全部 |
| [安装与部署](docs/user/install.md) | 平台管理员 |
| [管理员手册](docs/user/admin.md) | 平台管理员、审计员 |
| [个人助理使用说明](docs/user/ai/personal-assistant.md) | 员工 |
| [应用搭建（DSL 入门）](docs/user/app/dsl-basics.md) | 应用管理员、实施人员 |
| [业务用户手册](docs/user/business-user.md) | 业务用户 |
| [接入 MCP 客户端](docs/user/ai/mcp-clients.md) | Agent 使用者 |
| [开发者参考](docs/user/dev/capabilities.md) | 集成开发者 |
| [技术规范](docs/spec/00-README.md) | 开发人员（唯一权威） |
| [产品方案](ZeoKeel产品方案.md) | 了解为什么这样做 |

## 开发

```bash
cmake -S . -B build                         # 配置并生成品牌数据与资源
cmake --build build -j --target test-short  # 单元测试
cmake --build build -j --target test        # Go 测试分片 + 前端 + 扩展（含 PostgreSQL 19 集成测试，需要 docker）
cmake --build build -j --target check-go    # gofmt + vet + archcheck + speccheck + staticcheck
cmake --build build -j --target zeokeel     # 前后端并行编译，生成 bin/zeokeel
cmake --build build --target fuzz-dsl       # 改动 DSL 引擎后上线前：DSL 模糊测试 1 轮
```

编译与测试统一由 CMake 驱动；开发约定见 [`CLAUDE.md`](CLAUDE.md)（其他 agent 见 [`AGENTS.md`](AGENTS.md)），规格 `docs/spec/` 是唯一权威。CI 按功能拆成 `.github/workflows/` 下的几个工作流，由 `ci.yml` 编排；只改文档或官网时不触发。

品牌（名称、logo、界面文案、发件人与 TOTP 显示名）集中在 [`brands/`](brands/README.md)，OEM / 白标只需切换品牌目录并重新构建。

## 许可证

[MIT](LICENSE) © 2026 The zeokeel Authors
