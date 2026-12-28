# ZeoKeel 技术规范（v1.0 草案）

日期：2026-12-10（v2 产品改版修订：2026-12-11）
状态：草案，待评审

**v2 修订（2026-12-11）：** 产品定位改为 "描述需求、试用、发布"（2026-12-12 起产品显示名为 ZeoKeel，主标语 "按你的流程长出来的系统"，见 ADR-047；2026-12-17 起项目名与全部技术标识统一为 ZeoKeel / `zeokeel`，去掉 PaaS 后缀与旧代号，见 ADR-446）。新增：新建应用向导与 AI 构建（第 14 章）、测试版与正式版（第 6.20 节）、应用独立站点（第 12.12 节）、设计系统与控制台信息架构（第 12.10、12.11 节）、模板库（第 14.8 节）。决定见第 19 章 ADR-020 至 ADR-025，实施拆分见第 18.2 节。

本目录是 ZeoKeel 的**实现规范**。规范的目标是：开发人员拿到任意一章，不需要再问 "这里到底怎么做"。
文档之间如果冲突，以编号更大的 ADR（第 19 章）为准；ADR 没有覆盖的，以本目录中更具体的章节为准。

第 20 章（Agent 平台与前端工程）已转正：与第 03–19 章的同步记录见第 20.11 节，ADR-148～165 已写入第 19 章，MV3 里程碑见第 18 章。

`../../ZeoKeel产品方案.md` 是产品方案（讲为什么做）。技术内容以本规范为准，两者冲突时以本规范为准。

## 章节

| 章 | 文件 | 内容 |
|---|---|---|
| 00 | `00-README.md` | 索引、规范用语、术语、命名约定 |
| 01 | `01-product-scope.md` | 产品定义与定位、目标用户、核心使用旅程、用户角色、范围、功能清单（P0/P1/P2） |
| 02 | `02-tech-baseline.md` | 运行环境、语言、数据库、全部依赖的版本与许可证、升级策略 |
| 03 | `03-architecture.md` | 组件划分、职责、进程模型、代码仓库结构、请求链路 |
| 04 | `04-storage.md` | 平台库与应用库的表结构、角色、连接池 |
| 05 | `05-dsl.md` | DSL 完整规范：每个键、类型、校验规则、CEL 函数库 |
| 06 | `06-migration-engine.md` | DDL 迁移引擎；应用的创建与删除；测试环境（测试版）与发布到正式版 |
| 07 | `07-data-pipeline.md` | 查询编译器、写入管道、计算字段、软删除 |
| 08 | `08-authorization.md` | 权限模型：功能权限、数据范围、字段权限、共享、条件 |
| 09 | `09-identity.md` | 身份、登录、OAuth 授权服务器、IdP 对接、会话 |
| 10 | `10-capabilities-mcp.md` | 能力注册表、MCP 适配器、HTTP 适配器、**MCP 渐进式接入** |
| 11 | `11-workflow.md` | 流程引擎：自动化、审批、定时、任务队列、outbox |
| 12 | `12-ui-rendering.md` | 界面 DSL、渲染器、组件清单、前端工程；设计系统、控制台信息架构、应用站点 |
| 13 | `13-files-search.md` | 附件、全文检索、语义检索 |
| 14 | `14-ai-assistant.md` | 应用构建：新建应用向导、AI 构建助手（可选模块）、分步构建、模板库、示例数据 |
| 15 | `15-operations.md` | 配置文件、CLI、安装、升级、备份、日志、指标、告警 |
| 16 | `16-security.md` | 威胁模型、安全基线、检查清单 |
| 17 | `17-quality.md` | 测试分层、CI 门禁、性能目标 |
| 18 | `18-roadmap.md` | 里程碑、交付物、验收标准；v2 实施拆分（18.2） |
| 19 | `19-decisions.md` | 架构决策记录（ADR）与待决事项 |
| 20 | `20-agent-platform.md` | Agent 平台与前端工程：用户隔离运行时、Agent 运行模型、MCP/Skill 分发、计费与查账、助理工作台与浏览器插件、前端质量保障；同步记录见 20.11，实施批次见第 18 章 MV3 |
| 21 | `21-personal-agent.md` | 个人助理（定稿 2026-12-15，ADR-250）：每员工一个 AI 同事——助理工作台与人工 ⇄ AI 切换、自主度与审批卡、总是允许、定时任务、人设与记忆、浏览器连接器、文件；助理电脑沿用第 20 章会话运行时 + 持久工作区；渠道（IM / 邮件）与多模型推迟。章首 "定稿说明" 列出各节状态，冲突裁定见 21.22，ADR-172～186、250，分期见第 18 章 MV4 |
| 22 | `22-knowledge-base.md` | 企业知识库（2026-12-16，ADR-355～358）：多库、授权与知识库管理员、导入 txt/md/docx/PDF、每次导入后 AI 按 LLM Wiki 方式整体整理、人工编辑优先与版本、员工只读浏览、个人助理渐进式查阅 |
| 23 | `23-connectors-bots.md` | 连接器与企业机器人（第七轮，2026-12-16，ADR-377～412）：企业应用统一凭据；员工"我的连接器"（微信、飞书/钉钉/企业微信命令行连接器、自定义 MCP 含 OAuth）；对外发送闸门（一批确认一次、微信里回复同意）；企业机器人（只读绑定知识库的轻量问答，钉钉/飞书/企业微信/网页/服务号渠道） |

## 规范用语

| 用语 | 含义 |
|---|---|
| **必须** | 强制要求。不满足即为缺陷 |
| **禁止** | 强制禁止。出现即为缺陷 |
| **应当** | 默认要求。偏离时必须在代码评审中写明理由 |
| **可以** | 可选 |
| **MVP** | 里程碑 M1–M3 的范围（见第 18 章） |

## 术语

| 术语 | 定义 |
|---|---|
| 平台 | ZeoKeel 本身：一个 Go 进程 + PostgreSQL |
| 共享底座 | 全企业共用的规则与数据：组织、应用、能力、权限、审计。所有人、助理与外部 Agent 在同一套规则下读写（第 1.1.3 节） |
| 个人助理 | 每位员工一个的 AI 助理，以员工本人身份调用能力，权限不超过员工本人（第 1.1.3 节、第 21 章） |
| 主部门、兼职部门 | 人员所属部门中标记为主的那一个（每人至多一个）与其余部门；数据范围与审批人默认按主部门计算（第 1.1.4 节、第 4.5.2 节） |
| 直属上级 | 人员的汇报对象（`users.manager_id`），汇报线由它组成；数据范围 "下属"、审批人 "直属上级" 依赖它 |
| 部门负责人、分管领导 | 部门上设置的两个人（`leader_id`、`supervisor_id`），用于审批人选择（第 5.8 节） |
| 岗位、职级 | 跨部门的职务定义；人员可任多个岗位，主岗位的级别即职级（第 9.6 节） |
| 用户组 | 跨部门的人员集合，可整组授予平台角色或应用角色 |
| 平台角色 | 管平台的角色（`platform_admin`、`auditor`、`org_admin`、`app_creator`），不带应用数据权限（第 8.3 节） |
| 应用角色 | 应用 DSL 中定义的业务角色，决定在该应用内的功能、数据范围与字段权限（第 5.6 节） |
| 部署 | 一套 ZeoKeel 安装：一个平台库加上连接它的全部实例。**同一 PG 集群只允许一套部署**（第 4.2 节） |
| 部署 ID | `zeokeel init` 生成的 26 位 ULID，存在 `platform.setting` 的键 `deployment_id` 中，此后不变。用作 CloudEvents `source`（`zeokeel://<部署 ID>/<app>`，第 5.7.2 节）等需要区分部署的场合 |
| API 组名 | DSL 的 API 组名，固定为品牌 `apiGroup`（官方 `zeokeel.com`，`brands/<brand>/brand.json`），不由部署方选择；`zeokeel init` 写入 `platform.setting` 的只读键 `dsl.api_group`。DSL `apiVersion`、平台注解前缀、CloudEvents `type` 前缀、能力结果 `_meta` 键前缀都由它派生；二进制名、PG 角色、`x-zeokeel-*` 关键字等由品牌 `id` 派生（第 5.2.4 节，ADR-456） |
| 实例 | 一个运行中的 ZeoKeel 进程，登记在 `platform.instance` 中。生产环境可以有多个实例 |
| 应用（App） | 平台上的一个业务系统，例如 CRM。由一份 DSL 定义，拥有自己的一组 schema |
| 应用 key | 应用的稳定标识，`^[a-z][a-z0-9]{1,23}$`，创建后不可修改，不得使用保留名（见下文 "保留名"），例如 `crm` |
| DSL | 描述一个应用全部内容的声明式文档：数据模型、规则、权限、界面、MCP 暴露 |
| 对象（Object） | DSL 中的业务实体，例如 "商机"。对应一张物理表 |
| 字段（Field） | 对象的属性。大部分对应一列 |
| 记录（Record） | 对象的一行数据 |
| 稳定 ID | 对象、字段、视图等 DSL 元素创建时生成的 ID（类型前缀 + ULID），永不改变 |
| 短码 | 稳定 ID 或迁移 ID 中 ULID 部分的后 10 位，小写。用于派生物理名（索引、约束、触发器、回收站列等，第 6.4 节），使改名不影响派生名 |
| api_name | DSL 元素的程序名，可以修改，修改时物理名随之改名 |
| 能力（Capability） | 平台的一个功能单元，由 registry 统一鉴权、确认、审计。默认同时以 MCP 工具和 HTTP 接口暴露（例外见第 10.12 节） |
| 快照（Snapshot） | 某一时刻编译完成的 DSL + 物理结构 + 能力注册表，不可变 |
| 快照号 | 每个应用单调递增的整数。每次构建新快照 +1，包括 DSL 发布和**回填状态变化**（某个字段开始或完成回填）。保存在 `app_<key>_sys.current_state.snapshot_no`；`platform.instance.loaded`、`pending_confirmation.snapshot_no`、能力结果 `_meta` 中的 `com.zeokeel/snapshot` 都指快照号 |
| DSL 版本号 | 每个应用单调递增的整数，每次**发布** DSL +1，对应 `app_<key>_sys.dsl_version` 中的一行。一个 DSL 版本可以对应多个快照号（发布后的回填会产生新快照），因此**快照号 ≠ DSL 版本号**，禁止混用 |
| Principal | 一次调用的身份：用户、客户端、scope、角色、通道 |
| 迁移（Migration） | 把应用从一个 DSL 版本变更到另一个版本的过程。迁移 ID 为 `mig_` + ULID |
| 迁移权 | 一个应用同一时刻只允许一个迁移执行的租约，记录在 `current_state.open_migration_id` 与单调递增的 `fencing_token` 中，不依赖数据库连接存活（第 6.7 节） |
| 过渡触发器 | 迁移 expand 阶段安装在业务表上的临时触发器（`tg_<对象短码>_<迁移短码>`），使旧版本运行时的写入也满足新结构的要求（例如为新的 NOT NULL 列填默认值、按映射改写被删除的枚举值），在 contract 阶段删除（第 6.8、6.9 节） |
| 回填 | 以 `zeokeel_app_<key>_migrator` 按主键分批更新存量行，使其满足新 DSL（默认值、枚举映射、计算字段）。发布前回填在 online 阶段，发布后回填在 backfill 阶段；回填不递增 `row_version`、不写历史、不触发自动化（第 6.11 节） |
| 别名保留期 | 字段或对象改名后，旧名作为别名继续被查询、写入和 MCP 输入接受的天数，由 DSL `retention.aliasDays` 配置（默认 30，范围 0–365）。保留期内旧名不能被其他稳定 ID 使用（第 6.5 节） |
| 系统上下文 | 以内置 `system` 用户和 `rol_admin` 角色执行的事务，用于流程、审批后执行、引用清理、汇总重算（第 8.10 节）；流程中的 `system` 只能调用本应用的能力（第 11.4.2 节） |
| `system` 用户 | `zeokeel init` 创建的内置服务用户，固定 ID `00000000-0000-7000-8000-000000000001`，不能登录（第 4.5.2 节） |
| 管理员 | 拥有平台角色 `platform_admin` 的用户 |
| 应用管理员 | 拥有某个应用内置角色 `rol_admin` 的用户，可以修改该应用的 DSL |
| 应用构建者 | 拥有平台角色 `app_creator` 的用户（通常是业务负责人），可以自助新建应用，并自动成为所建应用的应用管理员（第 8.3 节） |
| 环境（env） | 应用的运行环境：`prod`（**正式版**，终端用户使用的应用）与 `test`（**测试版**，运行当前草稿的隔离副本）。每个应用最多一个测试环境；两者的业务数据、附件、审计、流程实例完全隔离（第 6.20 节） |
| 存储键 `<sk>` | 环境的物理名前缀：正式版 `<sk>` = `<key>`，测试版 `<sk>` = `<key>_test`。schema 名与应用 PG 角色名由它派生（`app_<sk>`、`zeokeel_app_<sk>_rw` 等）。应用 key 不含下划线，因此 `<key>_test` 不会与任何应用的存储键冲突 |
| 应用站点 | 终端用户使用应用的独立页面：正式版 `/a/<key>/`、测试版 `/t/<key>/`，外观由 DSL `Application.spec.branding` 声明，不出现平台控制台（第 12.12 节） |
| 控制台 | 平台管理员与应用构建者使用的界面：工作台、新建应用向导、模板库、构建工作室（`/studio/<key>/`）、平台管理（第 12.11 节） |
| 模板 | `dsl/templates/<name>/` 下的一套完整 DSL 与模板元数据（`template.yaml`），从模板新建应用时复制为草稿或首个版本（第 14.8 节） |
| 提议（Proposal） | AI 构建助手一轮对话产出的、已通过校验的资源级变更集合；用户逐项接受后才写入草稿（第 14.3 节） |

`platform_admin`、`auditor`、`rol_admin` 是平台的**业务角色**（存在 `platform.role_binding`、`app_<key>_sys.role_binding` 中），不是 PostgreSQL 角色；PostgreSQL 角色一律以 `zeokeel_` 开头（下文 "数据库角色"）。

## 占位符

| 占位符 | 含义 | 使用场合 |
|---|---|---|
| `<key>` | 应用 key | PostgreSQL 角色名与 schema 名，例如 `zeokeel_app_<key>_rw`、`app_<key>_sys` |
| `<sk>` | 环境的存储键：正式版为 `<key>`，测试版为 `<key>_test`（第 6.20 节） | 需要同时适用于两个环境的 schema 与角色名，例如 `app_<sk>_sys`、`zeokeel_app_<sk>_rw` |
| `<app>` | 应用 key（与 `<key>` 取值相同） | 能力 ID、MCP 工具与端点、CloudEvents `source`，例如 `<app>.<obj>.query`、`/mcp/apps/{app}` |
| `<obj>`、`<对象>` | 对象的 api_name | 能力 ID、文件路径 |
| `zeokeel.com` | 固定的 API 组名（第 5.2.4 节） | DSL `apiVersion`、注解前缀，例如 `zeokeel.com/v1`、`zeokeel.com/run-as` |
| `com.zeokeel` | API 组名按 `.` 分段逆序拼接 | CloudEvents `type`、`_meta` 键，例如 `com.zeokeel.record.created`、`com.zeokeel/snapshot` |
| `<对象短码>`、`<字段短码>`、`<迁移短码>` | 对应 ID 的短码 | 派生物理名 |

各章不得再使用 `<k>` 等其他写法表示应用 key。

## 全局命名约定

| 对象 | 规则 | 示例 |
|---|---|---|
| 项目名 | ZeoKeel（界面、浏览器标题、登录页、认证器 App、文档、代码与全部内部标识统一使用，不再区分产品显示名与产品代号；主标语 "按你的流程长出来的系统"，见第 1.1.1 节、ADR-047、ADR-446） | |
| 品牌目录 | `brands/`（唯一品牌来源，每个品牌一个子目录，如 `brands/official/`；目录内只保留 `brand.json`（品牌事实 + `i18n` 界面文案）与 `logo.svg`/`logo-dark.svg` 两张源 logo；派生图形与 `internal/brand/branddata.gen.go`、`web/packages/brand/src/brand.gen.json` 都在 CMake 配置/编译期生成，不入库；后端 `internal/brand` 包与前端 `@zeokeel/brand` 读取生成物，静态标识由 `cmake --build build --target brand-apply`（`tools/brandapply`）同步，图形由 `brandassets` 派生；`brands/` 目前为普通目录，后续可把 `ZEOKEEL_BRANDS_DIR` 指向独立私有品牌仓库，ADR-447、ADR-448、ADR-449） | |
| 二进制 | `zeokeel` | |
| Go module | `github.com/zeokeel/zeokeel`（仓库 https://github.com/zeokeel/zeokeel） | |
| 平台库 schema | `platform` | |
| 应用 schema | `app_<key>`、`app_<key>_sys`、`app_<key>_trash`、`app_<key>_bi`；测试环境 `app_<key>_test`、`app_<key>_test_sys`、`app_<key>_test_trash`（无 BI，第 6.20 节） | `app_crm`、`app_crm_test` |
| 数据库角色 | 全部以 `zeokeel_` 开头（PostgreSQL 角色是集群全局的，前缀避免与企业已有角色冲突）。登录角色：`zeokeel_admin`、`zeokeel_migrator`、`zeokeel_runtime`、`zeokeel_sql_<key>`、`zeokeel_bi_<key>`；平台功能角色：`zeokeel_platform_owner`、`zeokeel_platform_rw`；应用功能角色：`zeokeel_app_<key>_owner`、`_migrator`、`_rw`、`_bi`（第 4.2 节）；测试环境功能角色 `zeokeel_app_<key>_test_owner`、`_test_migrator`、`_test_rw`（第 6.20 节） | `zeokeel_app_crm_rw` |
| 稳定 ID | 类型前缀 + 26 位 ULID（大写 Crockford Base32） | `obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5` |
| 稳定 ID 前缀 | `app_` 应用、`obj_` 对象、`fld_` 字段、`trn_` 流转、`idx_` 索引、`rol_` 角色、`flw_` 流程、`apv_` 审批、`act_` 动作、`scr_` 脚本、`frm_` 表单、`viw_` 视图、`nav_` 导航、`prm_` 提示词、`con_` 连接器、`mig_` 迁移 | |
| 保留常量 ID | `rol_admin`：每个应用的内置管理员角色。它是唯一不带 ULID 的 ID，不得被 DSL 使用或生成 | `rol_admin` |
| 短码 | 稳定 ID 或迁移 ID 中 ULID 部分的**后** 10 位，小写（后 10 位是随机部分，碰撞概率可忽略；前 10 位是时间戳，同一时刻创建的元素会重复）。`rol_admin` 没有短码 | `t9q2w7e4r5` |
| 迁移 ID | `mig_` + 26 位 ULID；迁移短码按上一行规则取得 | `mig_01JF9A2B3C4D5E6F7G8H9J0K1M` |
| api_name | `^[a-z][a-z0-9]*(_[a-z0-9]+)*$`，长度 1–48，不含 `__`；不得使用保留名 | `opportunity_line` |
| 能力 ID | `<scope>.<path>`，全部小写；`<scope>` 为 `platform` 或应用 key（第 10.2 节） | `crm.opportunity.win` |
| 时间 | 存储一律 `timestamptz`；接口一律 RFC 3339，带时区 | `2026-12-10T08:00:00Z` |
| 时长 | DSL 与配置文件中的时长一律使用 Go `time.ParseDuration` 格式，另增加单位 `d`（= 24h）。可组合，禁止负值，禁止 ISO 8601 写法（`PT48H`） | `48h`、`3d`、`1d12h`、`90s`、`500ms` |
| 金额与小数 | 接口中一律为字符串 | `"1234.50"` |
| 语言 | 界面、错误信息、文档支持 `zh-CN`、`en-US`，默认 `zh-CN` | |

## 保留名

以下名字由平台占用，DSL 校验第 4 步（第 5.16 节）与名称规则（第 6.5 节）引用本表；使用时校验失败。

| 类别 | 保留名 | 原因 |
|---|---|---|
| 应用 key | `platform` `zeokeel` `public` `pg` `sys` `app` `admin` `sql` `bi` | 与平台 schema、角色名、PG 内置名或能力 scope 冲突 |
| 对象名、应用级 Action 名 | `file` `approval` `job` `catalog` `confirmation` `dsl` `migration` `role` `trash` `ui` `search` `assistant` `comment` `audit` `webhook` `view` `sql` `flow` `bi` `secret` `testenv` | 与 `<app>.<领域>.*` 能力冲突（第 10.2、10.4.2 节） |
| 流转名、对象级 Action 名、Conversion 名 | `query` `get` `aggregate` `create` `update` `assign` `delete` `restore` `history` `share` `unshare` `shares` `bulk_update` `bulk_transition` `bulk_delete` `import` `export` | 与每个对象生成的能力冲突（第 10.4.1 节） |
| 字段 api_name | 第 4.7 节的全部系统列名；PG 系统列名 `xmin` `xmax` `cmin` `cmax` `ctid` `tableoid`；以 `_` 开头的名字 | 与物理列冲突（第 6.5 节） |
| `Role` 名 | `admin` | 内置应用管理员角色 `rol_admin`（第 5.6、8.3 节） |
| `Approval` 名前缀 | `capability_` | 只用于能力审批（`Confirm = approval` 的能力，第 5.8、10.6.4 节）；普通审批不得使用该前缀 |
| 平台用户名 | `system` | 内置 `system` 用户（第 4.5.2 节） |

新增领域能力或生成动词时，必须同时修改本表和第 10.2 节。
