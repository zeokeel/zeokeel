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

平台自己的扩展一律用 `x-zeokeel-` 前缀（JSON Schema、JSON Forms 中）或 `metadata.annotations` 的 `zeokeel.com/` 前缀。

## 2. 资源的基本结构

每个资源是一个 YAML 文档（第 5.3.1 节）：

```yaml
apiVersion: zeokeel.com/v1      # 固定的 API 组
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
- 组名：固定为 `zeokeel.com`。导入时接受任意组名的资源（如旧示例的 `paas.example.com`），保存时统一改写为 `zeokeel.com`。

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

保存草稿和发布前，平台按以下顺序校验，返回全部错误（带资源、路径、行号）（第 5.16 节）：

1. YAML/JSON 语法；
2. 各 kind 的结构（JSON Schema）；已废弃的键在此报错（`Application.spec.mcp.enabled`、`Object.spec.mcp.hidden`）；
3. 内嵌标准：JSON Schema 元模式与允许的关键字（含互相矛盾的约束，如 `minLength` 大于 `maxLength`）、Open Workflow 文档与支持的子集、JSON Forms 结构、`Script` 能否编译；
4. 命名：api_name 规则、保留名、MCP 工具名长度与冲突、工具输入 Schema ≤ 8 KB；`core` 层工具数 > 30 时警告；
5. 引用：被引用的对象、字段、角色、审批、流程、脚本存在；还检查流程调用能力的参数、事件过滤、视图过滤值、仪表盘聚合、脚本中的 `ctx.call`（见下文 4.1.2）；
6. CEL：编译、类型检查、成本估算；行级条件与汇总过滤必须属于可翻译子集；事件触发流程中 `event` 的字段按订阅的事件核对；
7. 依赖：公式与汇总无环，汇总最多 3 层，状态机中每个状态都可达（否则警告）；
8. 运行时编译：前 7 步都通过后，按发布与加载时的同一条链路把草稿离线编译一遍（数据库结构、行级策略、BI 视图、建表计划、生成的能力、流程与审批定义、动作）。这里失败报 `runtime_compile`，定位到出错的资源；
9. 与当前版本的兼容性：生成迁移计划并给出风险等级。

#### 4.1.1 一次报出全部错误

某个资源语法或结构写错时，平台把它先放在一边，其余资源照常做第 3–7 步。一次保存就能看到所有资源的问题，不用改一处、存一次。由被放在一边的资源引起的连带错误（例如 "对象不存在"）不会报出来，改好它再保存时才会检查。第 8 步只在前 7 步全部通过后执行。

只有确实没有 `Application` 资源时才报 "缺少 Application 资源"。

#### 4.1.2 过了检查能保证什么

过了检查的草稿就能发布、能加载，不会到发布或运行时才发现写错。保存时会查出以下这类 "不报错、但永远不生效" 的问题（第 5.16 节）：

| 写在哪里 | 保存时检查 |
|---|---|
| 流程调用能力（`call: zeokeel`） | 参数按能力的输入定义检查类型、范围、枚举、格式、未知参数与必填，例如 "500 大于最大值 200"（错误码 `call_args`），见 [流程与审批](workflows-approvals.md#18-保存时的检查) |
| 流程的事件过滤（`schedule.on`、`listen.to`） | `type` 是平台事件或本应用流程 `emit` 的类型；`subject` 指向本应用存在的对象、审批、流程或入站接口；`data` 只含这类事件有的键；流转名与状态是该对象状态机里的值；`data.record` 中的字段存在、取值可能成立 |
| 流程表达式中的 `event` | `event.data.record.<字段>` 等按订阅的事件与对象核对，拼错字段名会报错 |
| 视图过滤 | `eq` / `ne` / `in` / `nin` 的值按字段类型与枚举检查（`$me` 等占位符除外） |
| 仪表盘 | 单对象部件的 `aggregate` 与多来源部件一样检查分组与指标字段 |
| 脚本 `ctx.call` | 写死的能力 ID 存在，写死的参数符合能力的输入定义；错误消息写明脚本中的第几行 |

运行时仍可能失败的只剩数据和环境类原因，例如记录不满足校验规则、外部接口不可用、调用者没有权限、能力在这期间被其他应用改掉。以下内容保存时查不到，留到运行时：

- 参数值是表达式（整值为 `${ … }`）、整个 `args` 是表达式、能力 ID 是表达式的调用；脚本 `ctx.call` 中用变量传入的参数；
- `call: mcp` 的参数；
- 拿不到能力定义的情况：离线校验时其他应用与平台的能力；其他应用的能力按保存时平台上的版本检查；
- 含外部对象的应用，第 8 步跳过数据模型及之后依赖它的部分（来源表结构要连库读取）。

已发布的版本加载时不再重新检查，新增的规则只在保存或发布新草稿时生效。

#### 4.1.3 诊断里有什么

每条诊断（`<app>.dsl.draft.validate` 与保存草稿返回的 `diagnostics`）包含：

| 字段 | 说明 |
|---|---|
| `severity` | `error` / `warning` |
| `step` | 第几步（1–8） |
| `code` | 错误码，例如 `structure`、`call_args`、`runtime_compile` |
| `kind` / `name` | 资源类型与名字 |
| `path` | 出错位置，JSON Pointer，相对资源根，例如 `/spec/do/0/find/with/args/limit` |
| `line` / `column` | 在整份 DSL 中的行列 |
| `message` | 中文说明 |

以下字段有值时才出现：

| 字段 | 说明 |
|---|---|
| `resourceId` | 资源稳定 ID |
| `resourceLine` | 在该资源内的行号；只读一个资源时用它定位 |
| `actual` | 出错位置当前的值（JSON，超过 200 字节时省略） |
| `rule` | 引用错误的类别：`ref.field`（字段）、`ref.role`（角色）、`ref.object`（对象） |
| `allowed` | 这个位置可以填的名字，最多 50 个 |
| `suggestion` | 与写错的名字最接近的候选（不区分大小写、相差不超过名字长度三分之一，且只有一个时才给） |
| `fix` | 可直接套用的修改，如 `[{"op": "replace", "path": "/spec/table/columns/2", "value": "amount"}]`，路径相对资源根 |

例如在表格视图的列中把字段 `amount` 写成 `amout`，诊断会给出 `allowed`（该对象的字段）、`suggestion: amount` 与对应的 `fix`。`rule`、`allowed`、`suggestion`、`fix` 只出现在字段、角色、对象的引用错误上；表达式内的错误只带行列。

#### 4.1.4 大应用的增量检查

DSL 达到 256 KB 以上时，编辑时的检查按资源缓存结论：改一个资源，只重查受它影响的部分。增量检查与全量检查的结果逐条相同（平台用差分测试保证）。**发布**时不用缓存，按发布时的内容完整检查一遍。

### 4.2 大应用的精确修改

应用的 DSL 可能有 1–5 MB，一次读不完。平台提供按需读取和按路径修改的能力，只读、只改需要的部分（第 5.17 节）。AI 配置助手改大应用时也用这些能力，见 [AI 配置助手](../ai/assistant.md#5-修改大应用)。

**读取**（只读，基线是当前草稿，没有草稿时是发布版本）：

| 能力 | 用途 |
|---|---|
| `<app>.dsl.outline` | 大纲：每个资源一行，含 kind、名字、稳定 ID、标题、起始行（`startLine`）、结束行（`endLine`）与行数、字节数、`hash` 与一行摘要（对象的字段、视图的对象与类型等）。可按 `kind` 过滤，`offset` / `limit`（≤ 1000）分页，`nextOffset` 非空时继续取 |
| `<app>.dsl.read` | 读一个资源（`<Kind>/<name>` 或稳定 ID），或其中一个路径（如 `/spec/stateMachine`）的原文，带资源 `hash` 与行号。超过 16 KB 时分页，用返回的 `nextLine` 作 `fromLine` 继续读。`deps: true` 时附带它引用的资源的摘要（字段名、类型、标题、必填、枚举、引用目标、状态机），不用再读那些资源全文 |
| `<app>.dsl.search` | 按文字搜索（默认不区分大小写），`regexp: true` 用正则，`keys: true` 也匹配键名；返回资源、路径、行号，最多 200 条 |
| `<app>.dsl.refs` | 查一个资源或对象字段（`Object/<对象>#<字段>`）被哪里用到：`sites` 是检查器认定的引用处（字段列表、表达式、权限、流程参数、事件过滤、脚本 `ctx.call` 等），`mentions` 是文字中出现但不算引用的地方（标题、说明等），供你判断 |

**修改**：`<app>.dsl.draft.save`（以及只校验不保存的 `draft.validate`、`draft.plan`）在按资源保存之外，还接受：

- `patches`：按路径改一个资源。每项 `{resource, ifHash?, ops}`，`ops` 中的 `op` 为 `set`（设值，键不存在时新增；路径末段写 `-` 表示追加到数组末尾）、`add`（插到数组某个下标前）、`remove`（删除）、`rename`（映射键改名，位置不变）。只改写涉及的地方，其余文本、注释和键的顺序保持不变。`ifHash` 填 `dsl.read` 或大纲返回的 `hash`，资源在此期间被别人改过时返回 `conflict`，不保存。不能用它改 `kind`、`metadata.name`、`metadata.id`。最多 500 项，每项最多 200 个操作。
- `renames`：改名并改写全部引用处。每项 `{target, to}`，`target` 写 `<Kind>/<name>`、稳定 ID，或对象字段 `Object/<对象>#<字段>`；最多 20 项。引用处由检查器确定，与 `dsl.refs` 是同一套规则；流程的 `document.name`、能力审批名 `capability_<对象>_<动作>` 这类随名字派生的名称一并改。稳定 ID 不变，发布时按改名处理，不会删除重建。有改不干净的引用处时返回错误，不保存。

示例：把 `opportunity` 对象中 `amount` 字段的标题改掉，再把字段 `amout` 改名为 `amount_total`：

```json
{
  "patches": [
    {"resource": "Object/opportunity", "ifHash": "<dsl.read 返回的 hash>",
     "ops": [{"op": "set", "path": "/spec/schema/properties/amount/title", "value": "合同金额"}]}
  ],
  "renames": [{"target": "Object/opportunity#amout", "to": "amount_total"}]
}
```

`patches` 在 `resources` / `remove` 之后按顺序应用，`renames` 最后执行。原有的整份保存与按资源保存不变。

### 4.3 离线编辑

也可以在本地用任意编辑器维护 DSL 文件，然后导入：

```bash
zeokeel dsl schema --out ./schemas          # 导出 JSON Schema，供本地编辑器补全
zeokeel dsl validate ./crm                  # 离线校验
zeokeel dsl export crm --out ./crm          # 导出当前发布版本
```

`zeokeel dsl validate` 与服务端保存时做同样的检查（含 CEL、按草稿生成的本应用能力参数与第 8 步运行时编译）；其他应用与平台的能力离线拿不到定义，不检查。它逐条打印 `文件:行:列: 错误：<Kind>/<name> <路径>: <说明>`，有错误时以非零状态退出。诊断带候选、建议或修复操作时，下面缩进列出：

```
views/customer_table.yaml:27:7: 错误：View/customer_table /spec/sort/0/field: …
    可选：code、name、level、updated_at、…
    建议：updated_at
    修复：replace /spec/sort/0/field = "updated_at"
```

资源 ID、资源内行号、实际值等其余结构化字段经 `<app>.dsl.draft.validate` 获取。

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
apiVersion: zeokeel.com/v1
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
apiVersion: zeokeel.com/v1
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
