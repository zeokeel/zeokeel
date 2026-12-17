# 18 里程碑与基础功能清单

每个里程碑结束时都是一个**可安装、可演示**的版本。时间按 4–5 人全职团队（3 后端、1–2 前端）估算。

## M1 数据底座（第 1–8 周）

**目标：** DSL 定义对象 → 建库建表 → 界面和 MCP 都能查询数据。

| 领域 | 基础功能 |
|---|---|
| 工程 | 仓库结构、CI（检查 + 单元 + 集成）、archcheck、许可证检查、配置、日志、`zeokeel init` / `serve` / `doctor` / `version` |
| 存储 | 平台库全部表；三个登录角色；应用 schema 与四个应用功能角色；连接池；`SET ROLE` 与会话变量 |
| 身份 | 本地登录、会话、首个管理员、用户和部门的增删改（能力） |
| DSL | `Application`、`Object`（文本、数字、小数、金额、日期、布尔、枚举、关联、人员）、JSON Schema 元模式、校验管道第 1–5 步、草稿与发布 |
| 迁移 | 新建应用、新建对象、新增可空列、新增索引（只做 expand + online 的 MVP 子集）；租约；快照 |
| 数据 | 查询编译器（filter、sort、分页、投影）、get、aggregate（count/sum） |
| 权限 | 应用 admin 角色；`Role` 的 `rows: all/owner`（查询编译器 + RLS） |
| 能力 | 注册表、调用管道、HTTP 适配器、MCP 适配器（无状态；同时接受 2025-11-25 无状态请求）。MCP 接入按第 10.9.5 节：应用端点 query、get、aggregate、`catalog_*`、`ui.manifest`；平台端点 `user_me`、`app_list`、`catalog_*`。OAuth AS（授权码 + PKCE（仅 S256）、CIMD、PRM、RFC 8707 `resource`） |
| 界面 | 平台框架、登录、应用列表、自动生成的列表页和详情页（只读）、DSL YAML 编辑器 |

**验收：** 用 YAML 定义一个含 5 个对象的应用并发布；在界面中浏览数据；Claude 通过 OAuth 连接应用端点，用自然语言查询并得到正确、按权限过滤的结果。

## M2 业务可用（第 9–16 周）

**目标：** 能用平台搭一个简单 CRM 并实际录入数据。

| 领域 | 基础功能 |
|---|---|
| 数据 | 写入管道全部步骤（第 7.5 节）；create / update / assign（负责人变更、公海领取）/ delete / restore；记录共享；`row_version`；历史；自动编号；公式 |
| DSL | 全部逻辑类型（除 sensitive、rollup）；`x-zeokeel-validations`；stateMachine；`Form`、`View(table/detail)`、`Navigation`；应用模板（内置 CRM 模板，从模板新建应用） |
| 迁移 | 改名（别名期）、改可空、改默认值、删除（回收站）、无损类型变更；计划展示；shadow 预演 |
| 权限 | 全部数据范围（含 subordinates、department、filter）；字段权限；`when`；共享 |
| 组织 | 部门树、用户组、闭包表维护；人员和部门选择器 |
| 能力 | MCP 写能力：create、update、assign、流转、delete、restore、share（第 10.9.5 节）；确认闸门、确认页与 `confirmation_get`；幂等；审计；MCP 接入阶段；客户端策略 |
| 界面 | JSON Forms antd 渲染器集合（全部基础控件和平台控件）；新建、编辑、流转按钮；表格视图（筛选、排序、列设置）；冲突处理 |
| 身份 | OIDC 登录；TOTP；重新认证；刷新令牌轮换；我的授权；`client_credentials` 服务账号（第 9.5 节） |

**验收：** 内置 CRM 模板（客户、联系人、商机、商机明细、跟进记录）完整可用；销售与经理的权限隔离通过端到端测试；Agent 创建商机、推进阶段，删除操作需要用户在确认页确认。

## M3 流程与 AI 搭建（第 17–26 周）

**目标：** 审批、自动化可用；Agent 能通过 MCP 修改应用结构。

| 领域 | 基础功能 |
|---|---|
| 流程 | 任务队列、outbox、事件总线、Open Workflow 1.1.0 执行器（第 5.7 节支持子集）、定时任务；记录回收站自动清理（`retention.trashDays`） |
| 审批 | `Approval` 全部 P0 能力（含 `reassign`）；审批中心界面；站内通知、邮件通知 |
| DSL | `Workflow`、`Approval`、`Action`、`Script`（goja）、rollup、`View(kanban/calendar)`；DSL 从 `v1alpha1` 升级到 `v1`（存储版本） |
| 迁移 | 全部阶段（含 backfill、contract、purge）；有损类型变更；新增 NOT NULL；回填进度 |
| 附件 | 本地与 S3 存储、上传下载（同源 `/files/*`，可选独立文件域名） |
| 能力 | 审批、附件、job、`<app>.dsl.*`、`<app>.migration.*`、`<app>.role.*`、`<app>.trash.list` / `purge` 进入 MCP；平台管理能力进入 MCP（第 10.9.5 节）；应用导出导入能力 `platform.app.export` / `import`（P0） |
| 界面 | DSL 发布与迁移进度页；看板；日历 |

**验收：** 内置 OA 模板（请假、报销、用印）可用；Claude 通过 MCP 为 CRM 新增 "回款" 对象和审批流，用户确认后生效，全程不停机；迁移混沌测试通过。

## M4 企业级（第 27–36 周）

| 领域 | 基础功能 |
|---|---|
| 数据 | 批量操作、导入导出（XLSX/CSV）、全文检索（中文分词）、文件文本提取；评论与 @ 提及（第 7.13 节）；BI 视图（第 6.18 节） |
| 流程 | 审批转交、加签、审批超时；流程实例查看与取消（`<app>.flow.list` / `get` / `cancel`）；Webhook；HTTP 连接器（`Connector`、`call: http`）；流程中的 `run: script`、`run: workflow`、`fork`；通知渠道 |
| 数据（续） | 跨应用引用（`x-zeokeel-ref` 跨应用）；回收站恢复（`<app>.trash.restore`） |
| 身份 | LDAP、WebAuthn、组织同步（企业微信、钉钉）；动态客户端注册（DCR，默认关闭） |
| 界面 | 仪表盘、可视化建模、移动端 H5、保存的视图（第 12.9 节） |
| 能力 | 批量、导入导出、全文检索、评论进入 MCP；MCP resources、prompts、`subscriptions/listen`（过滤键 `toolsListChanged`）（第 10.9.5 节） |
| 运维 | Helm chart、告警规则、`zeokeel app export/import` CLI 封装（能力本身为 P0，M3）、`files migrate`、`rotate-kek`（仅 CLI） |
| 质量 | 第 1.5 节全部性能指标达标；第三方渗透测试（应当，第 16.4 节） |
| AI | 内置 AI 配置助手（第 14 章） |

**验收：** 5000 用户、50 个应用的压测达标；在客户环境完成一次离线安装和升级演练。

## M5 增强（第 37 周起）

MCP Apps（对话内表单与卡片，第 12.8 节）；MCP Tasks 扩展（自研，第 10.10.3 节）；聚合端点；第三方 MCP 联邦；`call: mcp`（Open Workflow 1.0.2 起的标准调用，1.1.0 包含；Go SDK v4.1.0 已能解析，执行器按需实现）；语义检索；已有数据库接入（第 10.9.6 节）；审计哈希链；敏感字段加密与盲索引。

DSL 中 M5 起才支持、M1–M4 发布时被拒绝的功能键（`internal/schema/dsl/features.go` 中各里程碑的功能集合）：

| 领域 | 功能键 | 规格 |
|---|---|---|
| 单据引擎 | `Object.spec.relations[].composition`、`CEL: ref / parent / children`、`Object.spec.constraints`、`x-zeokeel-lookup`、`kind: Posting`、`kind: Conversion` | 第 5.5.11–5.5.12、5.18、5.19 节，ADR-060～066 |
| 组织授权 | `Role.spec.scopedByDepartment`（按部门授予的角色）、`Role.spec.permissions[].rows[].scope=departmentField`（按记录部门字段的数据范围） | 第 5.6、8.3、8.5 节，ADR-071、ADR-077 |
| 组织内多公司 | `Object.spec.company`（记录所属公司字段）、`Role.spec.permissions[].rows[].scope=company`（本公司及下属公司的数据范围） | 第 5.5.9、5.6、8.5 节，ADR-095 |
| 组织审批 | `Approval: 组织审批人、并行、抄送、审批人填写字段、退回与委托`（`FeatureApprovalOrg`：`managerChain` 等组织审批人、`parallel` / `join`、`cc` / `ccOn`、`editableFields`、`onReject` 对象写法、`dedupe`、`selfApprove`、`allowDelegate`） | 第 5.8.1 节，ADR-072～075 |
| 其他 | `x-zeokeel-encrypted`、外部对象注解、`call: mcp` | 第 5.5.10、10.9.6 节 |

平台侧的岗位与职级、离职交接、审批委托维护、LDAP 组织同步（ADR-070、076、078、079）不受功能集合限制，随平台版本提供。

注：MCP 2025-11-25 及更早版本客户端的**无状态**请求自 M1 起即被接受（go-sdk 内置，第 10.10.1 节）；有状态会话与服务端主动请求不提供。

## MV2 应用构建体验（v2，与 M4 并行，约 10–12 周）

**目标：** 业务负责人不写 YAML，从 "描述需求" 或模板出发，经测试版试用后发布一个可供终端用户在独立站点中使用的应用；上线后可对话式迭代（第 1.6 节使用旅程）。

| 领域 | 基础功能 |
|---|---|
| 测试环境 | 第 6.20 节全部：独立 schema 与角色、草稿自动同步、重置、清空、示例数据、外部副作用拦截、测试版 MCP 端点、角色视角 |
| AI 构建 | 第 14.3 节：提议、逐项接受与撤销、追问、自动修复循环；新建应用评测集 |
| 应用生命周期 | 应用构建者角色、`stage: draft` 创建、丢弃、`launched_at`；模板目录能力 |
| 界面 | 设计系统（第 12.10 节）；控制台重做（工作台、向导、模板库、构建工作室）；应用站点与测试版站点；移动端站点路由 |
| 模板 | 第 14.8 节 12 个模板（10 个新增）及示例数据 |

**验收：** 第 17.3 节 e2e 9–15 全部通过；一名未接触过平台的业务人员在 30 分钟内用模板（无 AI）或描述（有 AI）完成 "建应用 → 测试版试用 → 发布 → 终端用户使用" 的可用性测试，无需技术人员协助。

## MV3 Agent 平台

**目标：** 平台从 "业务数据平台" 演进为 "员工每天用" 的 Agent 平台：个人助理能跑长任务、能执行命令、能跨应用取数，同时有计费与审计。

**与 M1–M5 的关系**：M1–M5 是**功能领域**里程碑，MV3 是**能力层次**的独立交付线，不与 M5 串行。第 20 章的批次 `A1/B1/C1…` 在本里程碑下固定为 MV3-a、MV3-b…… 的名称。

**资源与节奏**：按本章基准的 4–5 人团队，MV3 的 62 周与 M1–M5（到第 37 周起）**不能以同一批人并行**——串行累加约 99 周。若并行，需另配一个 4–5 人小组（建议 2 后端、1 前端、1 测试/安全）；不增配就按串行排期。建议分三个发布门：门 1（约 16 周，a→c→b）不依赖沙箱，先产生计费、MCP 授权与前端质量的收益（可裁剪为只做 a+c 的 5 周，先验证计费/MCP 方向）；门 2（12–18 周，d）沙箱是最大不确定性；门 3（e～l）按依赖图推进。

| 批次 | 内容 | 硬依赖 | 工作量 | 章 |
|---|---|---|---|---|
| **MV3-a** | 计费四表 + 预扣结算 + 查账三视图 + 现有 assistant 接入 `usage_record` | — | 3 周 | 20.5 |
| **MV3-b** | 前端视觉回归 + 状态机化 + 交互状态矩阵 | — | 11 周 | 20.7 |
| **MV3-c** | MCP 按人授权（`mcp_grant` + `/admin/mcp`） | — | 2 周 | 20.4.1 |
| **MV3-d** | 沙箱运行时（`internal/sandbox` + `/admin/runtime` + CLI + 出网代理） | 02 章登记 `x/sys` | 12–18 周 | 20.2 |
| **MV3-e** | Agent 任务卡 + 状态机 + 调度器 | d、a | 3 周 | 20.3 |
| **MV3-f** | 崩溃恢复 + SSE + 卡片渲染 | e | 2 周 | 20.3.9、20.6.4 |
| **MV3-g** | 助理工作台界面 | f | 3 周 | 20.6.1–20.6.3 |
| **MV3-h** | Skill 体系 | e、c | 3 周 | 20.4.4 |
| **MV3-i** | 浏览器插件（Bridge + 扩展 + `/me/browser`） | f | 5 周 | 20.6.5 |
| **MV3-j** | 沙箱异步工具 + 外部等待 | e | 2 周 | 20.3.8 |
| **MV3-k** | 多 Agent 派活 + 黑板 | j | 4 周 | 20.3.10 |
| **MV3-l** | 外部 MCP 接入 Agent、部门预算、异常检测 | 各前置 | 3 周 | 20.4.3、20.5.4 |

**合计约 62 周**（含沙箱 12–18 周的区间取中值）。与 M1–M5 并行时按 4–5 人团队估算需要**额外人力**，或按串行累加。**建议顺序**：a、c、b（都不依赖沙箱，先产生商业价值并验证方向），然后 d → e → f → g。

**安全门**：MV3-d 完成前必须由一名非作者的评审人按第 16.7 节检查清单做安全评审（含容器逃逸负向用例）；评审通过前 `runtime.enabled` 在默认部署保持关闭，不得作为默认开启项发布。MV3-d 验收前置：`deploy/Dockerfile`/compose/helm 完成 root + `NET_ADMIN` + `ip`/`nft` + `/app/rootfs.tar` 改造；未完成前默认部署只能 `runtime.enabled=false`，启用时只能显式 `egress.network=off`（不得以 `auto` 回退环回作为“强制代理”验收）。沙箱相关 e2e 的运行环境见第 17.3 节（需要 Linux runner 与 `zeokeel runtime doctor` 通过）。**现状（ADR-298）：验收脚本与清单已备好，待在 CI 或用户环境执行（非作者验收）**——`deploy/acceptance/`（`sandbox-compose.sh`、`sandbox-kind.sh`、`escape-cases.sh`）、`docs/user/sandbox-acceptance.md`（步骤、负向用例期望、签字表），CI `test-sandbox-root`（sudo 运行真实沙箱用例）已写入 `.github/workflows/ci.yml` 但尚未在 CI 上跑过；签字表登记 PASS 前试点不开助理电脑。

**验收：** 第 17.3 节 e2e 16–25 全部通过（沙箱生命周期与隔离负向用例、出网流量记录、计费硬停、状态机与恢复、多 Agent、授权取最严、Skill 防提权、工作台、视觉回归门禁）；`zeokeel runtime doctor` 在不支持的宿主上失败并禁用沙箱、在支持的宿主上通过；一个完整任务（发起 → 沙箱执行 → 取数 → 产出文件 → 用户确认 → 完成）在关闭浏览器后仍能继续并最终完成，费用可在 `/me/usage` 查到。**性能与容量口径**（阈值在 D1 压测后填入本表，先固定度量项）：沙箱创建延迟 P50/P95、首次 exec 延迟、代理转发额外延迟、单实例可承载的活跃会话数、SSE 断线重连补齐时延；未达到本表记录的基线不得标为完成。

**与 MV2 的关系**：MV3 依赖 MV2 已完成（`assistant.enabled`、测试版、应用站点都是前提）；沙箱的"构建 / 运行长任务"能力复用 MV2 的 AI 构建助手模型接入。

## MV4 个人助理产品层（第 21 章，ADR-250）

**目标：** 在 MV3 Agent 平台之上，把助理做成员工每天用的 "AI 同事"：工作台、自主度与审批、通知闭环、定时任务、人设与记忆。范围以第 21 章章首 "定稿说明" 为准；第 21 章原 PA1–PA4 分期作废，以本节为准。

**已完成批次（MV3 各批 + 第二、三轮，2026-12-14～15）：**

| 批次 | 内容 | 依据 |
|---|---|---|
| MV3-a/c/d/e/f/g/h/i | 计费四表与预扣结算、MCP 按人授权、沙箱运行时、任务卡与调度、崩溃恢复与 SSE、助理工作台、Skill、浏览器插件 | 第 20 章，ADR-148～171 |
| 第二轮 · 计费 | 默认只计量不拦截（`billing.enforce`）、按需开户、平台时区账期、估算标记 | ADR-196、197 |
| 第二轮 · 授权与工具 | `mcp_grant` 只收紧（无匹配取应用 stage）、工具名点转下划线与目录工具瘦身 | ADR-195、198 |
| 第二轮 · 沙箱加固 | 出网拦截宿主 / 元数据 / 平台地址、磁盘上限、定时 GC、同运行时串行、交付变体、HOME 在工作区 | ADR-187～190、226 |
| 第二轮 · 浏览器 | 设备配对、保护期绕过修复、Agent 浏览器工具、插件包内嵌 | ADR-191～194 |
| 第二、三轮 · 工作台 | 默认首页、三栏与服务端会话、对话内处理、工作区文件、"问助理"、移动端入口、独立 AI 工作台外壳 | ADR-203～208、220～224 |
| 第三轮 · 审批与权限 | 外部内容标记、命令审批三选一、按钮式卡片；应用负责人 / 开发者 / 业务管理员与统一权限集 | ADR-200、241～243；ADR-227～240 |
| 第三轮 · 交付 | 无 docker 构建 rootfs、`zeokeel runtime rootfs import` | ADR-225 |

**第四轮（进行中，2026-12-15；迁移 0022–0025，B 包预留的 0026 未使用）：**

| 工作包 | 内容 | ADR |
|---|---|---|
| A 待我处理与通知 | 等待类状态通知（时限 8 小时，站内 + IM 通知渠道）、通知可点直达、`platform.confirmation.list` 与 "待我处理" 分组 | 244～247 |
| B 运维、文档与规格定稿 | Agent / 计费 / 沙箱指标与告警、系统状态健康卡、沙箱网段与端口池可配置、安装与员工文档、第 21 章定稿与本节、低成本性能项 | 248～251 |
| C1 定时任务 | 定时任务直接建任务、预设、结果写入会话并通知 | 252～255 |
| C2 人设与记忆 | 助理名字与人设、核心记忆、记忆工具、助理设置抽屉 | 256～259 |
| D 前端质量与员工上手 | 错误边界、首次使用引导、视觉回归基线、确认卡参数业务化 | 260～263 |
| E 总是允许 + 真实环境验收 | "总是允许" 规则（仅低 / 中风险写）；沙箱与浏览器插件真机验收、CI 沙箱任务 | 264～266 |
| r4web 联网 | 助理 `web_search`（管理员配置 SearXNG / Bing / Brave / Tavily / 博查 / 自定义接口）与 `web_fetch`（不限目标地址，用户决定）；结果按外部内容标记；搜索按次计量（迁移 0027）；"使用模型自带搜索" 推迟 | 271～274 |
| F 移动端对等 | 移动端对话、上传、站点 "问助理"、中断命令处理 | （并入 D 的 ADR-263 等） |

**安全门（沿用 MV3）：** 沙箱（助理电脑）与浏览器插件在 E 包真机验收与非作者安全评审通过前，试点只开 "助理 + 应用"。沙箱验收脚本与清单见 `docs/user/sandbox-acceptance.md`（ADR-298，待执行）。

**后续：**

| 批次 | 内容 | 依据 |
|---|---|---|
| 第五轮 | 记录 / 图表卡片与嵌入表单；文件增强（流式大文件、打包下载、保存为附件、上传原子化）；多模型 `platform.ai_model`；事件触发的定时任务；记忆每日日志；IM / 邮件双向渠道（视公网回调条件，可能更晚）；审批超时回灌与撤回；沙箱完整输出落盘；计费 cache token、部门快照与 `usage_daily`；浏览器结构化动作、标签组、组策略分发；compose 备份 sidecar；应用运营视图；"排序索引带 id" 结构迁移（目标硬件压测后定） | gaps-r4 P1-3、P1-11、P1-12、P2-1～P2-6、P2-11、P2-12；ADR-182、184、186 |
| 待定 | E3 外部等待、E4 多 Agent 与黑板、GrantToken、egress 明示；独立 sandbox-runner 与 gVisor；`internal/llm` 下沉；PWA 外壳缓存与扫码；SAML / CAS、Office 预览、附件版本 | ADR-177、183、202；gaps-r4 P2-2、P2-9、P2-10 |

## 18.1 基础功能总表（P0，M1–M3 必须完成）

| 类别 | 功能 |
|---|---|
| 平台 | 安装、升级、诊断；配置；日志指标追踪；用户、部门、用户组；本地登录与 OIDC；TOTP；平台设置；站内通知、邮件；平台审计 |
| 应用生命周期 | 新建（空白 / 模板）、DSL 草稿、校验、计划、发布、迁移（全部阶段）、停用、启用、删除、导出、导入 |
| 建模 | 对象、全部逻辑类型、关联、多对多、校验规则、公式、汇总、自动编号、状态机、索引 |
| 数据 | 查询、详情、聚合、新建、编辑、负责人变更（assign）、删除、恢复、历史、共享、记录回收站自动清理 |
| 权限 | 应用角色、成员绑定、功能权限、数据范围、字段权限、动作条件、RLS |
| 流程 | 事件、自动化流程、定时、审批（单人、会签、或签、条件分支、驳回、撤回、管理员指定审批人）、自定义动作（`Action`）与脚本（`Script`）、站内与邮件通知 |
| 界面 | 导航、表格、详情、表单、看板、日历、审批中心、确认页、OAuth 授权页、DSL 编辑器、迁移进度 |
| 附件 | 本地、S3、上传、下载、权限控制 |
| MCP | 平台端点与应用端点；OAuth（授权码 + PKCE、CIMD、client credentials）；全部能力的 MCP 暴露；渐进式披露；接入阶段；确认；幂等；审计 |

## 18.2 v2 实施拆分（应用构建体验）

v2（第 1.1.1 节）以 "MV2" 里程碑交付，与 M4 并行，预计 10–12 周。下列工作包按模块划分，依赖只写**硬依赖**（接口未就绪时可先按本规格的输入输出写桩并行开发）。每个包都按 TDD 交付（CLAUDE.md），"验收" 中的 e2e 编号指第 17.3 节。

| 包 | 名称 | 硬依赖 | 可并行 |
|---|---|---|---|
| WP1 | 后端 · 测试环境核心 | — | 与 WP4、WP5、WP6、WP8 并行 |
| WP2 | 后端 · 测试环境运行时行为 | WP1 | 与 WP3 并行 |
| WP3 | 后端 · 示例数据 | WP1 | 与 WP2 并行 |
| WP4 | 后端 · AI 构建助手 v2 | —（`testenv.get` 工具与 `allowTestWrites` 依赖 WP1/WP2，可后接） | |
| WP5 | 后端 · 应用构建者、应用生命周期与模板目录 | —（`testEnv` 参数依赖 WP1，可后接） | |
| WP6 | 前端 · 设计系统与控制台外壳 | — | 最先开始 |
| WP7 | 前端 · 新建向导与构建工作室 | WP6；接口 WP4、WP5、WP1 | |
| WP8 | 前后端 · 应用站点外壳与 branding | WP6（token）；`/t` 部分依赖 WP2 | |
| WP9a–e | 模板库（5 个并行子包） | 模板元数据格式（本规格）；集成测试依赖 WP3 | 彼此并行 |
| WP10 | 测试基础设施与 v2 端到端 | `fakellm` 可先做；e2e 依赖全部 | |

### WP1 后端 · 测试环境核心

- **范围：** `contract.Env`、`Principal.Env` / `ActAs`（向后兼容）；存储定位器 `(key, env) → <sk>`（`internal/store`）；平台库迁移 `0007_app_building`（`platform.app` 新列、`job` / `pending_confirmation` / `call_log` / `notification` 的 `env` 列、`launched_at` 回填）；`app_<key>_sys.intercepted_effect` 与 `approval_task.substituted_for`（应用系统表 DDL，含 `zeokeel upgrade` 对已有应用补列补表）；`internal/schema/testenv`：`testenv.provision` / `sync` / `reset` / `clear` 任务（第 6.20.2 节），迁移引擎测试策略（`Policy`）；`draft.save` / `draft.revert` 成功后去抖入队同步；快照与注册表按 `(key, env)` 分区（`registry.PutApp` 加 `env`、测试环境能力过滤，第 6.20.3 节），NOTIFY 与 `instance.loaded` 带环境；应用删除 / 丢弃连带删除测试环境（第 6.19.2 节）；能力 `<app>.testenv.get` / `sync` / `reset` / `clear` / `effects`。
- **不含：** 写入时的拦截与审批改派（WP2）、示例数据（WP3）。
- **验收：** 单元：定位器、计划的测试策略差异表（第 6.20.2 节每一行一个用例）、注册表测试分区不含被排除领域。集成（PG 19）：创建应用 → 测试环境的 3 个 schema 与 3 个角色存在且授权**恰好**等于第 4.2.4 节以 `<sk>` 代入的集合（与正式版授权对比测试）；草稿连续保存 5 次只产生 ≤ 2 次同步且最终一致；不可执行计划 → `blocked`，`reset` 后恢复且成员保留；`clear` 后全部业务表与列出的系统表为空、正式版不变；删除应用后两套 schema / 角色均不存在；`archcheck` 通过且第 3.3 节注入边表无新增。

### WP2 后端 · 测试环境运行时行为

- **范围：** HTTP `ZeoKeel-Env` / `ZeoKeel-Act-As` 请求头、`/api/capabilities?env=test`；MCP 端点 `/mcp/apps/{app}/test`（独立受众、PRM、`confirmation_get` 过滤）；registry 第 ② 步环境检查与兜底；authz 测试环境有效角色（测试绑定 ∪ 正式版隐式 `rol_admin`）、`roles_changed` 带 env、`ActAs`；workflow 拦截（Webhook、`call: http`、`call: mcp`、邮件、渠道、跨应用 / 平台 mutation）写 `intercepted_effect`；审批人改派与 `substituted_for`；`platform.notification.env` 与 "【测试版】" 前缀、链接 `/t/`；附件前缀 `apps/<key>/test/` 与正式版维护逻辑跳过该前缀；审计与 `call_log.env`、`platform.audit.query {env}`；测试环境审计 30 天保留与 `intercepted_effect` 清理。
- **验收：** 集成：同一能力 ID 在两环境中读写互不可见；正式版令牌访问测试版 MCP 端点 401（反之亦然）；测试环境中触发 Webhook 与 `call: http` 的流程——出站客户端零请求、`effects` 两条记录、流程继续到结束；跨应用 mutation 被拦截、跨应用 query 读到对方正式版；非成员审批人被改派给发起人且不收通知；`ZeoKeel-Act-As` 对非管理员与正式版返回 `forbidden`，对测试管理员按该角色裁剪查询结果；附件在两环境中不可互相下载。e2e 14。

### WP3 后端 · 示例数据

- **范围：** `internal/data/sample` 规则生成器（依赖排序、字段启发式词表、校验失败重试、计算字段经写入管道）；`<app>.testenv.seed` 任务（`runAutomations` 开关、结果统计）；模板 `samples/` 读取；`reset {seed: true}` 串联。
- **验收：** 单元：对第 5.5.4 节每种逻辑类型生成合法值（属性测试 1000 次，均通过 JSON Schema 与 CEL 校验或被计入 skipped）；环形引用对象能生成。集成：CRM 模板每对象 20 条全部写入、`skipped = 0`；带 `minimum` 与跨字段规则（结束日期晚于开始日期）的对象 `skipped/total < 5%`；`runAutomations: false` 时 outbox 无新行；12 个模板的 `samples/` 均能写入（与 WP9 联合）。

### WP4 后端 · AI 构建助手 v2

- **范围：** `internal/assistant`：内部工具 `propose_changes`、`ask_user`；候选组装与自动修复循环（`assistant.max_fix_rounds`）；提议 `items` / `requires`（引用分析复用 `dsl` 包）/ `baseContentHash` / `candidateHash`；`question` 片段与 `answers` 输入；SSE 新事件 `question`、`fix_round`；工具集去掉 `draft.save`，加入 `testenv.get` 与（`allowTestWrites` 时）测试环境 `create`；新应用的系统提示词（模板目录摘要、完整应用要求）。`internal/schema`：`draft.validate` / `draft.plan` 接受候选 `sources` / `remove`；`draft.save` 的 `remove` / `ifContentHash`；`<app>.dsl.draft.revert`。评测集 `test/fixtures/assistant/create/`（≥ 20）。
- **验收：** 单元：假模型脚本驱动——一次错误后修复成功；超过轮数返回带错误的提议；`requires` 对 "视图依赖新对象"、"流转依赖新审批"、"角色引用新对象" 三类正确；工具集中没有任何 mutation（`allowTestWrites` 时只有测试环境 `create`，且 `Principal.Env = test`）。集成：`ifContentHash` 不一致返回 `conflict` 且不保存；`draft.revert` 使草稿等于正式版时草稿变为 `discarded`；候选校验不写 `dsl_version`。评测：新建应用评测集通过率 ≥ 85%（基线随模型记录），原 50 个用例通过率不低于 v1 基线。

### WP5 后端 · 应用构建者、应用生命周期与模板目录

- **范围：** 平台角色 `app_creator`（`platform.role.bind` 可授予，第 8.11 节授权表）；`platform.app.create` 新输入（`description`、`stage`、`testEnv`）、风险调整为 medium、`app.max_unlaunched_per_user`；`stage: draft` 的创建流程（空白 Application 发布 + 模板改写后存草稿，第 6.19.1 节）；`launched_at` 在首次发布时设置；`platform.app.discard`；`platform.app.list` / `get` 新字段（`branding` 经 `platform.AppInfo`、`myAccess`、构建中可见性）；`platform.template.list` / `get` 与 `platform.TemplateCatalog`（`cmd/zeokeel` 包装 `dsl/templates`，解析 `template.yaml` 与计算 `scope`）；`oa`、`crm` 补 `template.yaml`。
- **验收：** 集成：`app_creator` 能建应用、成为 `rol_admin`、不能删除 / 停用 / 导入、不能看到他人应用；第 6 个构建中应用返回 `conflict`；`discard` 对已上线应用 `conflict`、对构建中应用完成删除（含测试环境）；`stage: draft` + 模板 → 正式版只有空白 Application、草稿为模板内容且 key 已改写；首次发布后 `launched_at` 非空且幂等；`template.list` 的 `scope` 计数与 DSL 一致（对 12 个模板的快照测试）。

### WP6 前端 · 设计系统与控制台外壳

- **范围：** `packages/ui/src/theme`（token、`antdTheme`、CSS 变量、Biome 写死数值检查）；第 12.10.4 节组件（`PageHeader`、`EmptyState`+插图、`StatusTag`、`EnvBadge`/`EnvBanner`、`AppCard`、`TemplateCard`、`StepWizard`、`ChangeList`（含 Monaco DiffEditor）、`QuestionCard`、`KpiCard`）；`ConsoleShell`（浅色顶栏、导航、平台管理分组）；工作台与终端用户门户（第 12.11.2 节）；路由重组与旧地址重定向（第 12.2 节）；修复 v1 试用问题（工作台崩溃、新建应用报错、黑色顶栏），列表输出 `{items}` 的类型化取值与错误边界。
- **验收：** 单元：token 对比度（全部文字 / 背景组合 ≥ 4.5:1）、`StatusTag` 自动配色规则、`ChangeList` 依赖勾选逻辑、重定向映射表。组件快照与可访问性检查（axe 规则以 Playwright 内置可访问性快照替代，不新增依赖）。e2e 9（冒烟，三种身份，0 / 12 个应用）。设计评审：控制台 6 个主要页面截图与第 12.10 节逐条核对通过。

### WP7 前端 · 新建向导与构建工作室

- **范围：** `/new` 五步向导（第 14.6 节）与分步构建（第 14.7 节，嵌入 `designer`，"常用对象" 片段库）；`packages/renderer` 的 `manifestFromDsl` 与四种预览（关系图、表单、列表、流程图）；`packages/assistant` 的提议 / 追问 / 修复进度 / 逐项接受 / 撤销接受 / 过期提议；`/templates` 与详情页；构建工作室外壳与页面：概览（下一步建议、变更清单与逐项撤销）、AI 构建、设计器各页的同步状态、测试版页（状态、种子数据、成员、拦截记录、重置清空）、发布页（差异、计划、测试状态、外部副作用、邀请使用者、复制测试成员）、外观设置（实时预览、Logo 读取与校验）。
- **验收：** 单元：向导步骤推导（由 app / draft / testenv 状态）、接受状态由哈希推导、预览 manifest 与后端 `ui.manifest` 对同一 DSL 的结构一致（契约测试，按管理员视角比较 objects / views / forms）。e2e 10、11、12、13。

### WP8 前后端 · 应用站点外壳与 branding

- **范围：** 后端：`Application.spec.branding`（Go 类型、生成的 JSON Schema、校验：data URI 类型与大小、对比度警告、`home` 引用）、`ui.manifest` 的 `app` 字段、`internal/web` 的 `/a/*`、`/t/*`、`/studio/*` 回退与移动端 302、路由白名单（第 10.12 节）。前端：`SiteShell`（两种导航布局、用户菜单、切换应用、首页规则、状态页）、测试版色带与提示条、角色视角切换（`ZeoKeel-Act-As`）、`@zeokeel/api-client` 按站点前缀自动带 `ZeoKeel-Env`、登录 `returnTo`、`document.title` 与 favicon；移动端 `/m/a`、`/m/t` 路由与 branding、底部标签栏。
- **验收：** 单元：branding 校验（每条规则正反用例）、`home` 解析、`returnTo` 只接受站内路径。集成：manifest 在两环境中返回各自 DSL 的 branding。e2e 15；e2e 10 中终端用户部分。

### WP9 模板库（a–e 并行）

| 子包 | 模板 |
|---|---|
| WP9a | `expense`、`contract`（财务） |
| WP9b | `purchase`、`inventory`（采购与供应链） |
| WP9c | `asset`、`visitor`（行政）+ `oa`、`crm` 的 `template.yaml` 与 `samples/` |
| WP9d | `itsm`、`project` |
| WP9e | `recruit`、`inspection` |

- **范围：** 每个模板的 DSL（第 14.8.2 节范围清单全部条目）、`template.yaml`、`samples/`（每对象 10–30 条，互相引用一致）、截图位文件名（截图在 WP6/WP8 完成后补拍，未补拍前用分类插图）、说明文案。
- **验收：** `go test -tags ne ./dsl/templates/`（第 14.8.1 节全部检查）；集成：从模板创建（`stage: draft`）→ 测试环境同步成功 → `samples/` 全部写入；e2e 11 中该模板的主流程用例（例如报销：提交 → 两级审批 → 付款）；第 14.8.2 节范围表逐项核对清单签字。

### WP10 测试基础设施与 v2 端到端

- **范围：** `test/e2e/fakellm`（OpenAI 兼容、按用例脚本返回文本与工具调用、支持流式；只用标准库 / Node 内置模块，不新增依赖）；e2e 外部 HTTP 假服务（验证拦截）；e2e 9–15 的编写与 CI 接入；评测集运行脚本纳入 CI 的手动作业。
- **验收：** e2e 9–15 在 CI 中稳定通过（连续 10 次无抖动）；第 17.3 节原有 1–8 不回归。
