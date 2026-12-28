# ZeoKeel 用户文档

ZeoKeel——按你的流程长出来的系统。它是企业内部署、MIT 协议开源的业务应用平台，分两层（规格第 1.1.3 节）：

- **共享底座**：组织架构、业务应用、权限与审计，全公司共用一套规则和一份数据。每个应用由一份 DSL 定义，平台负责建库建表、权限、界面和 MCP 暴露。
- **个人助理**：每位员工一个，用日常语言交代事情，助理以本人身份调用底座的能力去办，权限不超过本人。

人员、部门、岗位、用户组、平台角色、应用角色、助理、外部 Agent 这些概念的关系见规格 [第 1.1.4 节 组织模型](../spec/01-product-scope.md#114-组织模型v3)。

本文档按读者组织。内容以技术规范 [`docs/spec/`](../spec/00-README.md) 为准，文中 "第 X 节" 均指规范章节；标注 P1 / P2 的功能在对应里程碑提供（规格第 18 章）。官网文档站按版本提供本目录：每个发布版本一套，页面顶部可以切换到你所安装的版本。

## 按角色阅读

| 我是 | 从这里开始 |
|---|---|
| 第一次部署、想尽快用起来 | [快速开始](getting-started.md) |
| 平台管理员（企业 IT） | [安装与部署](install.md) → [管理员手册](admin.md) |
| 应用管理员 / 实施人员 | [DSL 入门](app/dsl-basics.md) → [模板使用](app/templates.md) |
| 业务用户 | [个人助理使用说明](ai/personal-assistant.md) → [业务用户手册](business-user.md) |
| 想让 Claude、Cursor 等 Agent 使用平台 | [接入 MCP 客户端](ai/mcp-clients.md) |
| 集成开发者 | [能力清单](dev/capabilities.md)、[HTTP 接口](dev/http-api.md)、[错误码](dev/errors.md) |

## 目录

### 1. 安装与部署

- [快速开始](getting-started.md)：从空机器到员工能用助理和第一个应用，附上线前检查清单
- [安装与部署](install.md)：环境要求与安装前检查、单 compose 部署、首次启动、修改配置、从任意 1.0.x 升级（各版本结构版本与回滚规则）、备份恢复、KEK、按现象排障、卸载
- [备份与恢复演练](restore.md)：停服备份 `./data`（数据库、附件、工作区与磁盘镜像）、恢复步骤与 `zeokeel doctor --after-restore`
- [助理电脑上线验收](sandbox-acceptance.md)：单 compose 部署下的真实沙箱命令、隔离检查、重启/升级/备份演练与签字表

### 2. 管理员手册

- [管理员手册](admin.md)：平台角色、用户、部门与用户组、身份源（IdP）、OAuth 客户端与服务账号、平台设置、应用管理、审计、平台任务、系统状态与监控告警、AI 助理就绪清单、助理电脑（用户隔离运行时）启用、浏览器插件

### 3. 应用搭建

| 文档 | 内容 |
|---|---|
| [DSL 入门](app/dsl-basics.md) | DSL 结构、资源类型、编辑与校验流程、`Application`、`Prompt` |
| [对象与字段](app/objects-fields.md) | `Object`、字段类型、扩展关键字、关联、公式、汇总、自动编号、索引 |
| [校验规则与 CEL](app/validation-cel.md) | `x-zeokeel-validations`、CEL 变量与函数库、空值处理、可翻译子集 |
| [状态机](app/state-machine.md) | 状态、流转、守卫、流转参数、带审批的流转 |
| [权限与数据范围](app/roles-permissions.md) | `Role`、权限条目、数据范围、字段权限、动作条件、共享、成员管理 |
| [表单、视图与导航](app/forms-views.md) | `Form`、`View`（表格、看板、日历、仪表盘、详情）、`Navigation` |
| [流程与审批](app/workflows-approvals.md) | `Workflow`（事件、定时）、平台事件、`Approval` |
| [动作与脚本](app/actions-scripts.md) | `Action`、`Script` |
| [连接器、Webhook 与密钥](app/connectors.md) | `Connector`、Webhook、应用密钥（P1） |
| [模板使用](app/templates.md) | 12 个内置模板（CRM、OA、报销、合同、采购、库存、资产、访客、IT 工单、项目、招聘、巡检） |
| [发布与迁移、回收站、漂移处理](app/publish-migration.md) | 迁移计划、风险、执行阶段、改名、回滚、回收站、漂移 |

### 4. 业务用户手册

- [个人助理使用说明](ai/personal-assistant.md)：交代任务、确认卡与命令审批、连接浏览器、助理电脑与文件、数据谁能看
- [业务用户手册](business-user.md)：切换应用与待办、列表、表单、流转、审批（含转交、加签）、附件、评论、检索、通知推送、移动端、个人设置、常见问题

### 5. 接入 AI

| 文档 | 内容 |
|---|---|
| [接入 MCP 客户端](ai/mcp-clients.md) | 端点、Claude / Cursor 接入步骤、OAuth 授权与 scope、确认页、我的授权、服务账号 |
| [MCP 接入阶段与渐进式披露](ai/mcp-stage-disclosure.md) | `mcp.stage`、客户端策略、工具分层与目录工具、里程碑 |
| [个人助理使用说明](ai/personal-assistant.md) | 员工使用个人助理（业务语言） |
| [AI 配置助手](ai/assistant.md) | 开启、使用流程、能力边界、数据与隐私 |

### 6. 开发者参考

| 文档 | 内容 |
|---|---|
| [能力清单](dev/capabilities.md) | 对象能力、应用能力、平台能力（第 10.4、10.13 节） |
| [HTTP 接口](dev/http-api.md) | `/api/call`、查询过滤语法、聚合、附件、OAuth 端点 |
| [错误码](dev/errors.md) | 错误结构、错误码、确认返回 |

## 术语

| 术语 | 含义 |
|---|---|
| 应用 | 平台上的一个业务系统（如 CRM），由一份 DSL 定义；应用 key 如 `crm` |
| 对象 / 字段 / 记录 | 业务实体（如 "商机"）/ 其属性 / 一行数据 |
| 能力 | 平台的一个功能单元，同时以界面操作、HTTP 接口和 MCP 工具暴露 |
| 平台管理员 | 拥有平台角色 `platform_admin` 的用户 |
| 应用负责人 | 拥有某应用内置角色 `admin`（界面称 "应用负责人"）的用户，可修改该应用的 DSL 与成员；另有应用开发者、业务管理员两个内置角色 |
| API 组名 | 固定为 `zeokeel.com`，部署时不需要设置；DSL 的 `apiVersion` 为 `zeokeel.com/v1` |
| 确认页 | 高风险操作由发起人本人在浏览器中确认的页面 `/confirm/<id>` |

完整术语表见规格第 00 章。
