# DSL 入门

本文面向应用管理员（拥有某应用内置角色 "应用管理员" 的用户）。规格依据：第 5 章。

## 1. 什么是 DSL

一个应用的数据模型、业务规则、权限、界面、MCP 暴露全部由一份 DSL 定义，平台是 DSL 的运行时（第 1.1 节）。DSL 由公开标准组合而成（第 5.1 节）：

| 内容 | 采用的标准 |
|---|---|
| 资源外层结构 | Kubernetes 资源模型（`apiVersion` / `kind` / `metadata` / `spec`） |
| 字段与约束 | JSON Schema 2020-12 |
| 表达式（校验、公式、条件、守卫、行级权限） | CEL |
| 自动化流程 | Open Workflow 1.1.0（表达式只用 CEL） |
| 事件 | CloudEvents 1.0.2 |
| 表单布局 | JSON Forms UI Schema |

平台自己的扩展一律用 `x-zeokeel-` 前缀（JSON Schema、JSON Forms 中）或 `metadata.annotations` 的 `<api-group>/` 前缀。

## 2. 资源的基本结构

每个资源是一个 YAML 文档（第 5.3.1 节）：

```yaml
apiVersion: paas.example.com/v1      # 组名是部署时 init --api-group 设定的值
kind: Object
metadata:
  name: opportunity                  # 必须；程序名，同一应用同一 kind 内唯一
  title: 商机                         # 必须；显示名
  titles:                            # 可选；其他语言
    en-US: Opportunity
  description: 一次潜在的销售机会       # 应当提供；会进入 MCP 工具描述，给模型和人看
  labels: {}
  annotations: {}
spec: {}
```

- `metadata.id` 是稳定 ID。新建资源时可以省略，保存草稿时平台自动生成并写回（保留原有注释和键顺序）；之后不可修改。
- **改名**：只改 `metadata.name`，保持 `metadata.id` 不变。字段改名同理（保持 `x-zeokeel-id`）。
- 名称规则（api_name）：`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`，长度 1–48，不含 `__`；不得使用保留名（第 00 章 "保留名"）。
- 组名：导入时接受任意组名的资源，保存时统一改写为本部署的组名（第 5.2.4 节）。本文档示例使用 `paas.example.com`。

## 3. 资源类型一览

| kind | 每个应用的数量 | 作用 | 参考 |
|---|---|---|---|
| `Application` | 1 | 应用全局设置 | 本文第 5 节 |
| `Object` | 多个 | 业务对象：字段、关系、校验、计算、状态机、索引 | [对象与字段](objects-fields.md) |
| `Role` | 多个 | 应用角色与权限 | [权限与数据范围](roles-permissions.md) |
| `Workflow` | 多个 | 自动化流程 | [流程与审批](workflows-approvals.md) |
| `Approval` | 多个 | 审批流程 | [流程与审批](workflows-approvals.md) |
| `Action` | 多个 | 自定义动作 | [动作与脚本](actions-scripts.md) |
| `Script` | 多个 | 脚本（JavaScript） | [动作与脚本](actions-scripts.md) |
| `Form` | 多个 | 表单布局 | [表单、视图与导航](forms-views.md) |
| `View` | 多个 | 列表、看板、日历、仪表盘、详情 | [表单、视图与导航](forms-views.md) |
| `Navigation` | 1 | 应用菜单 | [表单、视图与导航](forms-views.md) |
| `Prompt` | 多个 | MCP 提示词模板 | 本文第 6 节 |
| `Connector` | 多个（P1） | 外部 HTTP 接口 | [连接器与 Webhook](connectors.md) |

（第 5.3.2 节）

## 4. 编写、保存与发布的流程

```
编辑草稿 → 保存草稿 → 校验 → 生成迁移计划 → 发布（确认）→ 迁移执行 → 新版本生效
```

1. 打开 "应用管理 → DSL"（路由 `/apps/:app/admin/dsl`）。编辑器基于 Monaco，按各 kind 的 JSON Schema 提供补全与校验（第 12.5 节）。
2. 编辑的是**草稿**。每个应用同时最多一个草稿。"保存" 调用 `<app>.dsl.draft.save`。
3. "校验" 调用 `<app>.dsl.draft.validate`，错误标注到行号。
4. "发布" 先调用 `<app>.dsl.draft.plan` 展示迁移计划（步骤、风险、影响），确认后调用 `<app>.dsl.publish`。详见 [发布与迁移](publish-migration.md)。

### 4.1 校验顺序

保存草稿和发布前，平台按以下顺序校验，每一步失败都返回全部错误（带资源、路径、行号）（第 5.16 节）：

1. YAML/JSON 语法；
2. 各 kind 的结构（JSON Schema）；已废弃的键在此报错（`Application.spec.mcp.enabled`、`Object.spec.mcp.hidden`）；
3. 内嵌标准：JSON Schema 元模式与允许的关键字、Open Workflow 文档与支持的子集、JSON Forms 结构、`Script` 能否编译；
4. 命名：api_name 规则、保留名、MCP 工具名长度与冲突、工具输入 Schema ≤ 8 KB；`core` 层工具数 > 30 时警告；
5. 引用：被引用的对象、字段、角色、审批、流程、脚本存在；
6. CEL：编译、类型检查、成本估算；行级条件与汇总过滤必须属于可翻译子集；
7. 依赖：公式与汇总无环，汇总最多 3 层，状态机中每个状态都可达（否则警告）；
8. 与当前版本的兼容性：生成迁移计划并给出风险等级。

### 4.2 离线编辑

也可以在本地用任意编辑器维护 DSL 文件，然后导入：

```bash
zeokeel dsl schema --out ./schemas          # 导出 JSON Schema，供本地编辑器补全
zeokeel dsl validate ./crm                  # 离线校验
zeokeel dsl export crm --out ./crm          # 导出当前发布版本
```

导出目录结构（第 5.3.3 节）：

```
<key>/
  application.yaml
  objects/<name>.yaml
  roles/<name>.yaml
  workflows/<name>.yaml
  approvals/<name>.yaml
  actions/<name>.yaml
  scripts/<name>.yaml      # spec 中写 sourceFile: <name>.js
  scripts/<name>.js
  forms/<name>.yaml
  views/<name>.yaml
  navigation.yaml
  prompts/<name>.yaml
  connectors/<name>.yaml
```

也可以是一个用 `---` 分隔的多文档 YAML 文件。导入即整份保存草稿（`<app>.dsl.draft.save`）。

## 5. `Application`

```yaml
apiVersion: paas.example.com/v1
kind: Application
metadata:
  name: crm                      # 必须等于应用 key，不可修改
  title: 客户关系管理
  description: 管理线索、客户、商机、合同与回款
spec:
  defaultLocale: zh-CN
  timezone: Asia/Shanghai        # 必须；today()、定时触发、日期截断按此时区
  icon: briefcase
  mcp:
    stage: readonly              # off | readonly | write_confirm | write；默认 readonly
    exposure: progressive        # full | progressive；默认 progressive
    approvalDecideConfirm: human # human | none：经 MCP 审批是否需要人工确认
    defaultRisk:                 # 只能调高
      delete: medium
      bulk: high
  bi:
    enabled: false               # P1：生成 BI 只读视图
  recordHistory:
    enabled: true                # 字段级变更历史
  retention:
    trashDays: 30                # 回收站保留天数，7–365
    aliasDays: 30                # 改名后旧名作为别名保留天数，0–365
  webhooks: []                   # P1，见连接器与 Webhook
```

| 键 | 必须 | 说明 |
|---|---|---|
| `defaultLocale` | 否 | `zh-CN`（默认）/ `en-US` |
| `timezone` | 是 | IANA 时区名 |
| `mcp.stage` | 否 | MCP 接入阶段，见 [MCP 接入阶段](../ai/mcp-stage-disclosure.md#1-应用的-mcp-接入阶段) |
| `mcp.exposure` | 否 | 工具披露方式，见 [渐进式披露](../ai/mcp-stage-disclosure.md#2-渐进式披露) |
| `mcp.approvalDecideConfirm` | 否 | 默认 `human` |
| `mcp.defaultRisk.delete` / `.bulk` | 否 | `low` / `medium` / `high` / `critical`；低于平台默认值时校验失败 |
| `bi.enabled` | 否 | 默认 `false`（P1） |
| `recordHistory.enabled` | 否 | 默认 `true`；对象可单独覆盖 |
| `retention.trashDays` / `aliasDays` | 否 | 见示例注释 |
| `webhooks[]` | 否 | P1，见 [连接器与 Webhook](connectors.md) |

（第 5.4 节）

## 6. `Prompt`

提示词模板映射为 MCP 的 `prompts/list` 与 `prompts/get`（MCP 资源与提示词在 M4 提供，第 10.9.5 节）：

```yaml
apiVersion: paas.example.com/v1
kind: Prompt
metadata:
  name: weekly_report
  title: 销售周报
  description: 汇总我负责的商机本周进展
spec:
  arguments:
    - {name: week, description: 周的起始日期 YYYY-MM-DD, required: false}
  messages:
    - role: user
      text: |
        使用 opportunity_query 查询我负责且本周（从 {{week}} 开始）有更新的商机，
        按阶段分组汇总金额，标出停滞超过 14 天的商机。
```

`{{参数名}}` 在 `prompts/get` 时替换为参数值；未提供的可选参数替换为空串；必填参数缺失或传入未声明的参数会报错（第 5.13、10.10.1 节）。

## 7. 下一步

- 从模板开始：[模板使用](templates.md)
- 定义对象与字段：[对象与字段](objects-fields.md)
