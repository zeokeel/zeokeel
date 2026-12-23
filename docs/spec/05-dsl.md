# 05 DSL 规范

## 5.1 设计原则：由公开标准组合而成

一个应用的 DSL 同时决定三件事：**业务规则**、**界面生成**、**数据存到哪里**。为了让 DSL 能跟着标准一起升级，DSL 不自创格式，而是按层采用公开标准；没有标准的部分，用带命名空间的扩展补充。

| 层 | 采用的标准 | 版本（`zeokeel.com/v1` 固定） | 用途 |
|---|---|---|---|
| 资源封装与版本 | Kubernetes 资源模型约定（KRM：`apiVersion` / `kind` / `metadata` / `spec`）及其多版本转换模式 | 约定文档，无版本号 | 每个 DSL 文件的外层结构；DSL 自身的版本升级 |
| 数据模型与字段校验 | JSON Schema | 2020-12 | 对象的字段、类型、约束。同一份 Schema 直接用于 MCP 工具的 inputSchema、前端表单、前后端校验 |
| 表达式 | CEL（Common Expression Language） | cel-spec v0.25.1（`cel.dev/cel-go` v0.33.4 所实现的版本，其 `go.mod` 依赖 `cel.dev/expr` v0.25.1） | 校验规则、计算字段、条件、守卫、行级权限条件、界面显隐 |
| 业务规则的写法 | Kubernetes CRD 的 `x-kubernetes-validations` 模式（在 Schema 中嵌入 CEL 规则：`rule` / `message` / `messageExpression` / `reason` / `fieldPath` / `optionalOldSelf`，以及引用 `oldSelf` 的状态转换规则），平台增加 `when` | 约定 | 对象级、字段级校验规则（5.5.5） |
| 流程与自动化 | Open Workflow Specification（原 CNCF Serverless Workflow）DSL | 1.1.0（官方 Go SDK v4.1.0 支持；兼容 1.0.x 文档） | 自动化流程 |
| 事件 | CloudEvents | 1.0.2 | 记录事件、流转事件、审批事件的格式；流程之间、平台与外部之间的事件 |
| 表单布局 | JSON Forms UI Schema | 与 `@jsonforms/core` 3.9 一致 | 表单的分组、布局、显隐规则 |
| 对外接口描述（生成，不手写） | OpenAPI | 3.2.1 | 由能力注册表自动生成 `/api/openapi.json` |
| 对话内界面（P2） | MCP Apps 扩展 `io.modelcontextprotocol/ui` | 2026-01-26 | |

**没有公开标准、需要平台自定义的部分：** 列表、看板、日历、仪表盘等视图；导航；审批（人工任务）；角色与数据权限；对象到 PG 表的存储映射。这些都定义为 `zeokeel.com/v1` 下的独立 `kind`，字段命名风格与 KRM 一致。`zeokeel.com` 是固定的 API 组名（5.2.4）。

**扩展的命名规则：** 嵌入在标准文档中的所有平台扩展，一律使用 `x-zeokeel-` 前缀（JSON Schema、JSON Forms 中），或放在 `metadata.annotations` 的 `zeokeel.com/` 前缀下。这样不会与标准未来新增的关键字冲突。`x-zeokeel-` 是产品名前缀而不是域名，不随 API 组名变化。

**与标准的偏离（明确声明）：**

- `metadata.id`、`metadata.title`、`metadata.titles`、`metadata.description` 是平台扩展字段，Kubernetes 的 ObjectMeta 中没有。
- Open Workflow 规范要求运行时必须支持 jq 表达式；平台只支持 CEL，因此是该规范的**受限子集实现**，不声称完全符合规范（5.7）。

### 5.1.1 为什么不采用其他候选

| 候选 | 不采用的原因 |
|---|---|
| BPMN 2.0 | XML 体积大，2014 年后未更新，Go 生态没有维护中的实现 |
| SCXML（状态机） | 2015 年后冻结，XML，无 Go 实现。状态机采用自定义结构，语义参照 SCXML 的状态与转换 |
| OPA / Rego | 引入第二种表达式语言；Rego 嵌入 Go 时把策略编译成 SQL 的能力未经验证。行级条件改用 CEL 的可翻译子集（第 8 章），详见 ADR-007 |
| Cedar | Go 实现不支持部分求值，无法编译出 SQL 行过滤条件 |
| OData CSDL、LinkML | 表达力强但体积大、Go 生态弱；JSON Schema 已经能覆盖字段层，关系用扩展关键字表达 |
| A2UI | 面向 Agent 动态生成界面，不适合定义 CRUD 视图 |

## 5.2 版本与升级

### 5.2.1 两层版本号

1. **DSL 版本**：`apiVersion: zeokeel.com/v1`（组名见 5.2.4）。它固定了 5.1 表中每个标准的版本。
2. **内嵌标准自己的版本**：每份内嵌文档同时带上自己的版本标记，例如 JSON Schema 的 `$schema`、工作流的 `document.dsl: '1.1.0'`。

### 5.2.2 升级规则（参照 Kubernetes CRD 多版本）

- 任何内嵌标准升级到不兼容的新版本时，平台发布新的 DSL 版本（例如 `zeokeel.com/v2`）。
- 平台同时支持最近两个 DSL 版本。其中一个是**存储版本**：数据库中只保存存储版本。
- 加载旧版本文档时，通过**中心辐射式转换**（以存储版本为中心，每个版本只实现与存储版本之间的双向转换）自动转换成存储版本。
- 平台升级时，`zeokeel upgrade` 会把所有应用的 DSL 转换到新的存储版本，并作为一个普通的 DSL 版本发布（不涉及 DDL 时不需要迁移；应用 schema 的操作经 `zeokeel_migrator` 再 `SET ROLE` 到各应用的 owner 执行，第 15.4 节）。
- `zeokeel dsl convert --to v2` 可以离线转换 DSL 文件（只改版本，组名保持输入文件中的组名）。
- 内嵌标准发布兼容的小版本（例如 Open Workflow 1.0.x → 1.1.0）时，平台在当前 DSL 版本内直接支持，文档中的 `document.dsl` 可以是任一支持的版本（`zeokeel.com/v1`：`1.0.0`、`1.0.1`、`1.1.0`）。

### 5.2.3 版本状态

| apiVersion | 状态 |
|---|---|
| `zeokeel.com/v1alpha1` | M1–M2 开发期间使用，不承诺兼容 |
| `zeokeel.com/v1` | M3 起的存储版本，承诺兼容 |

### 5.2.4 API 组名

DSL 的 API 组名**固定**为品牌的 `apiGroup`（`brands/<brand>/brand.json`，ADR-456）；官方品牌为 `zeokeel.com`，DNS 反转形式为 `com.zeokeel`。本规范规则与示例直接写作 `zeokeel.com` / `com.zeokeel`；OEM 品牌改 `apiGroup` 后由 `brand-apply` 同步全仓静态文本（`brands/README.md`）。

- **确定方式：** 不由部署方选择，没有 `--api-group` 参数，也没有 compose 环境变量。后端从 `internal/brand`（`brand.APIGroup`、`brand.APIGroupReversed`）读取；`zeokeel init` 把它写入 `platform.setting` 的 `dsl.api_group`（第 15.3.2 节），运行时各组件从该设置读取。品牌生成器校验 `apiGroup` 为合法 DNS 名：只含小写字母、数字、`-`、`.`，至少含一个 `.`，总长 ≤ 63 字符；不符时 CMake 配置失败。
- **不可修改：** `dsl.api_group` 为只读设置，`platform.settings.update` 拒绝修改该键。启动（第 3.5 节）与 `zeokeel doctor` 检查它等于当前二进制的 `brand.APIGroup`，不一致时拒绝启动（换了品牌的二进制不能接管其他品牌初始化的库）。
- **派生的标识：**

| 标识 | 形式 | 值 |
|---|---|---|
| DSL `apiVersion` | `zeokeel.com/v1alpha1`、`zeokeel.com/v1` | `zeokeel.com/v1` |
| `metadata.annotations` 的平台前缀 | `zeokeel.com/` | `zeokeel.com/run-as`、`zeokeel.com/external` |
| CloudEvents `type` 前缀（5.7.2） | `com.zeokeel.` | `com.zeokeel.record.created` |
| 能力结果 `_meta` 键前缀（第 10.3 节） | `com.zeokeel/` | `com.zeokeel/snapshot` |

  反转组名是组名按 `.` 分段后逆序拼接（`zeokeel.com` → `com.zeokeel`）。
- **不随组名变化的产品名标识：** 二进制 `zeokeel`、PG 角色前缀 `zeokeel_`、schema 名、`zeokeel_*` NOTIFY 通道、`x-zeokeel-*` 扩展关键字（JSON Schema 扩展关键字不是域名）、默认目录函数名 `call: zeokeel:1.0.0@default`、事件 `source` 的 `zeokeel://` 方案。这些由品牌 `id` 派生（ADR-447）。
- **导入兼容：** `zeokeel app import`、`<app>.dsl.draft.save` 接受任意组名的资源（`kind` 与版本必须受支持），保存时把 `apiVersion` 的组名、`metadata.annotations` 中的平台注解前缀、事件类型（`Workflow` 的事件过滤、`Application.spec.webhooks[].events` 等）的前缀统一改写为 `zeokeel.com`（基于原始 YAML 文本修改，5.3.1）。用途是导入其他品牌或旧示例（如 `paas.example.com`）写的 DSL。导出的 DSL 一律使用 `zeokeel.com`。`zeokeel dsl validate` 离线校验时同样接受任意组名。
- **Schema 与模板：** 各 kind 的 JSON Schema（`zeokeel dsl schema`、`<app>.dsl.schema`）与内置应用模板（`dsl/templates/`）都直接使用 `zeokeel.com`。

### 5.3.1 资源封装

每个 DSL 资源都是一个 YAML 文档（也可以是等价的 JSON）：

```yaml
apiVersion: zeokeel.com/v1
kind: <Kind>
metadata:
  name: <api_name>          # 必须；同一应用、同一 kind 内唯一；规则见第 00 章 api_name 与 "保留名" 表
  id: <稳定 ID>              # 保存草稿后必须存在；新建时可省略，由平台生成；此后不可修改（平台扩展字段）
  title: <显示名>            # 必须；默认语言的显示名（平台扩展字段）
  titles:                   # 可选；其他语言（平台扩展字段）
    en-US: Opportunity
  description: <说明>        # 应当提供；用于 MCP 工具描述，面向模型和人（平台扩展字段）
  labels: {}                # 可选；键值对，用于筛选和分组
  annotations: {}           # 可选；zeokeel.com/ 前缀保留给平台
spec: {}                    # 各 kind 自己的内容
```

- `metadata.titles`：键为 BCP 47 语言标记（如 `en-US`、`zh-TW`），值为该语言的显示名。界面按用户语言（个人设置中的界面语言）选显示名：先取完全相同的标记（不区分大小写）；否则用户语言与应用默认语言（`Application.spec.defaultLocale`，即 `title` 所用的语言）主语言相同时用 `title`；再取主语言相同的第一项（按键排序，如用户 `en-GB` 取 `en-US`）；都没有时回落 `title`（ADR-052）。站点界面使用 `Application`、`Object`、`View`、`Form`、`Action` 的 `titles`；字段的多语言显示名用字段扩展关键字 `x-zeokeel-titles`（5.5.3）。MCP 工具描述、审计、通知等服务端文本只用 `title`。
- `metadata.id`：新建资源时可以省略，平台在保存草稿时生成（前缀按第 00 章稳定 ID 前缀表）并写回；保存草稿后每个资源都必须有 `id`。之后提交的版本中如果同一资源的 `id` 与已有值不一致，校验失败。
- 平台写回 DSL 时（例如自动生成 `id`、把 `call: zeokeel` 规范化为完整形式），基于该资源保存的原始 YAML 文本修改，保持原有的键顺序和注释（5.3.3）。
- 改名：修改 `metadata.name`，保持 `metadata.id` 不变。
- 画布布局注解 `zeokeel.com/layout`：可视化建模（第 12 章）把用户拖动后的节点位置保存在资源自身的这个注解中，值为 JSON 字符串 `{"<图>": {"<节点>": [x, y]}}`（整数像素）。图名：`Object` 上的 `stateMachine`（节点 = 状态值）与 `relations`（对象关系图，节点固定为 `self`，即该对象自己的位置）；`Workflow` 上的 `workflow`（顶层 `do` 的任务名）与 `workflow:<路径>`（嵌套任务列表，路径为相对 `spec` 的 `.` 分隔路径，如 `for` 任务 `loop` 的循环体为 `workflow:do.0.loop.do`）；`Approval` 上的 `approval`（节点 = 步骤名，开始 / 结束为 `__start` / `__end`）。没有保存位置的节点由设计器自动布局；删除的节点由设计器在下次写入时清理。该注解只影响设计器显示：平台不校验其内容（必须是字符串），不参与迁移计划（只改布局时计划没有步骤，但仍产生新的内容哈希与版本）。

### 5.3.2 资源类型一览

| kind | 每个应用的数量 | 作用 | 标准 |
|---|---|---|---|
| `Application` | 1 | 应用的全局设置 | 自定义 |
| `Object` | 多个 | 业务对象：字段、关系、校验、计算、状态机、索引 | JSON Schema + CEL |
| `Role` | 多个 | 应用角色与权限 | 自定义 + CEL |
| `Workflow` | 多个 | 自动化流程 | Open Workflow 1.1.0 + CloudEvents |
| `Approval` | 多个 | 审批流程定义 | 自定义 + CEL |
| `Action` | 多个 | 自定义动作 | 自定义 |
| `Script` | 多个 | 脚本源码（JavaScript，goja 执行） | ECMAScript（goja 支持的子集，5.9.2） |
| `Form` | 多个 | 表单布局 | JSON Forms UI Schema |
| `View` | 多个 | 列表、看板、日历、仪表盘、详情、透视表、甘特图、树形列表 | 自定义 |
| `Navigation` | 1 | 应用菜单 | 自定义 |
| `Prompt` | 多个 | MCP 提示词模板 | MCP prompts |
| `Connector` | 多个（P1） | 外部 HTTP 接口 | 自定义（结构参照 Open Workflow 的 `call: http`） |
| `Posting` | 多个（M5 起，ADR-065） | 流转时原子加减目标对象（库存余额、预算占用） | 自定义 + CEL |
| `Conversion` | 多个（M5 起，ADR-066） | 单据转换（下推）：由源单据生成目标单据并回写已转数量 | 自定义 + CEL |
| `Inbound` | 多个（ADR-081、082） | 入站接口：第三方回调、邮件网关推送到 `/hooks/<app>/<name>`，调用本应用能力或产生事件 | 自定义 + CEL |
| `PublicForm` | 多个（ADR-086） | 公开表单：外部人员无需账号在 `/p/<app>/<name>` 提交，创建对象记录并可凭链接查看进度 | 自定义 + CEL |
| `PrintTemplate` | 多个（ADR-087） | 打印模板：正式单据、标签的 HTML 版式 | Go `html/template` 子集 + CSS Paged Media |

**不属于 DSL 的声明式资源：`Skill`（ADR-161、第 20.4.4 节）**

第 20 章提出的 `kind: Skill` 与本章其余资源有本质区别，**不进入 DSL**，理由如下：

| | DSL 资源（`Object`、`Workflow` …） | `Skill` |
|---|---|---|
| 归属 | 属于**某一个应用**，随应用导入导出、随迁移计划变更 | **平台级**，可被多个应用的任务使用 |
| 存储 | `dsl_version` 中的 YAML 文本，随快照编译 | `platform.skill` 表（第 4.5.10 节），由能力管理 |
| 变更方式 | 草稿 → 校验 → 迁移计划 → 发布 | `platform.skill.create` / `update` 直接生效 |
| 授权 | 应用角色（第 8 章） | `skill_grant` 按部门/组/用户分发（第 8.11.1 节） |
| 资源头 | `apiVersion: zeokeel.com/v1` + `metadata.{name,id,title,titles}` | 同一套资源头字段，`apiVersion` 同为 `zeokeel.com/v1`（第 5.2.4 节） |

因此：

- `zeokeel dsl validate` / `export` / `apply` **不处理** `Skill` 文档；把 `kind: Skill` 放进 DSL 目录会报错（"`Skill` 不是应用资源，请用 `platform.skill.*` 管理"）。
- `Skill` 的 YAML 结构以第 20.4.4 节的示例为准，服务端以 `platform.skill.spec` 保存原文，`metadata.id` 由平台生成（与 DSL 资源的稳定 ID 规则一致）。
- **不用 `kind: Skill` 进 DSL 的收益**：Skill 可跨应用复用，且不需要为它设计迁移计划（它没有数据库结构变更）；把它塞进应用 DSL 会导致同一 Skill 在 20 个应用里各存一份副本。

### 5.3.3 存储与文件布局

- **数据库是唯一事实来源。** 每个 DSL 版本（含草稿）保存为 `app_<key>_sys.dsl_version` 的一行（DDL 见第 6.17 节）；每个应用同时**最多一个草稿**（`status = 'draft'`，唯一索引保证），发布时草稿行获得版本号并变为 `published`。每行同时保存两份内容：
  - `content jsonb`：规范化 JSON，`{"resources": [...]}`，按 `(kind, metadata.name)` 排序。编译、校验、比较版本差异只使用 `content`。
  - `sources jsonb`：每个资源的原始 YAML 文本，`{"<资源 id>": "<yaml 文本>"}`。以 JSON 提交的资源，平台把它转换为 YAML 文本后保存。
- 保存时平台解析每段 `sources` 文本，得到的结果必须与 `content` 中对应资源一致（由平台生成 `content`，客户端不能单独提交 `content`）。
- DSL 编辑器（第 12.5 节）与平台写回（5.3.1）基于 `sources` 中的原始文本修改，保留注释与键顺序；导出使用原始文本。
- **导出格式**（`zeokeel dsl export <key> --out <目录>`，第 15.2 节）为一个目录：

```
<key>/
  application.yaml
  objects/<name>.yaml
  roles/<name>.yaml
  workflows/<name>.yaml
  approvals/<name>.yaml
  actions/<name>.yaml
  scripts/<name>.yaml        # Script 的元数据，spec 中写 sourceFile: <name>.js
  scripts/<name>.js          # Script 的 spec.source 导出为独立文件
  forms/<name>.yaml
  views/<name>.yaml
  navigation.yaml
  prompts/<name>.yaml
  connectors/<name>.yaml
  postings/<name>.yaml
  conversions/<name>.yaml
```

- 也可以导出为一个多文档 YAML 文件（`---` 分隔）。导入时两种格式都接受；导入时 `sourceFile` 被读入并替换为 `source`，数据库中不保存 `sourceFile`。

## 5.4 `Application`

```yaml
apiVersion: zeokeel.com/v1
kind: Application
metadata:
  name: crm                      # 必须等于应用 key，不可修改；不得使用第 00 章保留的应用 key
  id: app_01JF8Z...
  title: 客户关系管理
  description: 管理线索、客户、商机、合同与回款
spec:
  defaultLocale: zh-CN
  timezone: Asia/Shanghai        # 日期计算（today()、定时触发）使用的时区
  icon: briefcase                # 图标名，取自前端图标库
  branding:                      # v2：应用站点外观（第 12.12 节）；全部可选
    title: 销售管理               # 站点标题与浏览器标签名；默认 metadata.title
    logo: data:image/svg+xml;base64,PHN2ZyB4bWxucz0i…   # 可选；data URI（规则见下表）
    primaryColor: '#3358D4'      # 主题色；默认取设计系统主色（第 12.10.1 节）
    navLayout: sidebar           # sidebar | top；默认 sidebar
    home: auto                   # 站点首页：auto（Navigation 第一项）| todo（我的待办）| <View 名>
    density: comfortable         # comfortable | compact
    footer: 由信息部维护，问题请联系分机 8000   # 可选，纯文本
  mcp:
    stage: readonly              # off | readonly | write_confirm | write，见第 10.9.3 节；默认 readonly
    exposure: progressive        # full | progressive，见第 10.9.1 节；默认 progressive
    approvalDecideConfirm: human # human | none：经 MCP 调用 approval.decide 是否需要人工确认，见第 11.5.3 节
    defaultRisk:                 # 生成能力的默认风险等级覆盖，只能高于或等于第 10.1.2 节的默认值
      delete: medium
      bulk: high
  bi:
    enabled: false               # 是否生成 app_<key>_bi 视图（P1，第 6.18 节）
  recordHistory:
    enabled: true                # 是否记录字段级变更历史
  retention:
    trashDays: 30                # 回收站保留天数（字段、对象、软删除记录），范围 7–365
    aliasDays: 30                # 改名后旧名作为别名保留的天数，范围 0–365
  webhooks:                      # P1，第 11.7 节
    - name: erp_sync             # api_name，应用内唯一
      url: https://erp.example.com/hooks/zeokeel   # 出站规则见第 16.6 节
      events: [com.zeokeel.record.created, com.zeokeel.record.transitioned]   # 5.7.2 中的 type
      secretRef: erp_webhook_key # 签名密钥的引用名
```

| 键 | 必须 | 说明 |
|---|---|---|
| `defaultLocale` | 否 | `zh-CN`（默认）/ `en-US` |
| `timezone` | 是 | IANA 时区名 |
| `calendar` | 否 | 平台工作日历名（第 4.5.9 节，ADR-090）：工作日函数省略日历参数时（5.15.2）与对象 `sla` 未写 `calendar` 时（5.5.13）使用；默认 `default`。必须是已存在的日历（校验第 5 步） |
| `mcp.stage` | 否 | 见第 10.9.3 节。取代旧的 `mcp.enabled`：`stage: off` 即关闭应用的 MCP 端点；`mcp.enabled` 出现时校验失败 |
| `mcp.exposure` | 否 | 见第 10.9.1 节 |
| `mcp.approvalDecideConfirm` | 否 | 默认 `human` |
| `mcp.defaultRisk.delete` / `.bulk` | 否 | `low` / `medium` / `high` / `critical`；低于第 10.1.2 节默认值时校验失败 |
| `bi.enabled` | 否 | 默认 `false` |
| `recordHistory.enabled` | 否 | 默认 `true`；对象可用 `history` 覆盖（5.5.9） |
| `retention.trashDays` / `aliasDays` | 否 | 见示例注释 |
| `branding.title` | 否 | 1–40 字符；默认 `metadata.title` |
| `branding.logo` | 否 | `data:` URI，媒体类型只允许 `image/png`、`image/webp`、`image/svg+xml`，base64 解码后 ≤ 48 KB（校验第 2 步）。界面只以 `<img>` 显示（SVG 中的脚本不会执行），不内联到 DOM；同时用作站点 favicon。未提供时显示 `icon` 与 `primaryColor` 组成的图标块 |
| `branding.primaryColor` | 否 | `^#[0-9A-Fa-f]{6}$`；与白色的对比度 < 3:1 时校验给出**警告**（不失败），站点上主色按钮的文字改用深色（第 12.10.1 节） |
| `branding.navLayout` | 否 | `sidebar`（默认，左侧菜单）/ `top`（顶部菜单，适合菜单项 ≤ 7 的应用；超出部分折叠为 "更多"） |
| `branding.home` | 否 | `auto`（默认）/ `todo` / 本应用的 `View` 名（校验第 5 步检查存在） |
| `branding.density` | 否 | `comfortable`（默认）/ `compact`；用户个人偏好（`platform.ui.preferences`）优先 |
| `branding.footer` | 否 | 纯文本 ≤ 200 字符，按文本显示，不解析链接与 HTML |
| `webhooks[]` | 否 | `name`、`url`、`events`（非空，取 5.7.2 的 type）、`secretRef` 均必须。`secretRef` 指向 `app_<key>_sys.secret` 中的一条记录（以 DEK 加密存储，第 4.6 节）；DSL 中只写引用名，不写密钥 |

## 5.5 `Object`

### 5.5.1 完整示例

```yaml
apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: opportunity
  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E4R5   # 下文以 "..." 结尾的 ID 是为排版省略，实际均为完整 26 位 ULID
  title: 商机
  description: 一次潜在的销售机会，从线索确认到赢单或输单
spec:
  titleField: name                 # 记录的显示名取自哪个字段
  schema:                          # JSON Schema 2020-12
    $schema: https://json-schema.org/draft/2020-12/schema
    type: object
    required: [name, customer]
    properties:
      name:
        type: string
        title: 商机名称
        maxLength: 200
        x-zeokeel-id: fld_01JF8Z7A...
      customer:
        type: string
        format: uuid
        title: 客户
        x-zeokeel-id: fld_01JF8Z7B...
        x-zeokeel-ref:
          object: customer
          onDelete: restrict       # restrict | setNull | cascade
      amount:
        type: string
        title: 预计金额
        x-zeokeel-id: fld_01JF8Z7C...
        x-zeokeel-type: money       # 见 5.5.4
        x-zeokeel-precision: 18
        x-zeokeel-scale: 2
      discount:
        type: number
        title: 折扣
        minimum: 0
        maximum: 1
        x-zeokeel-id: fld_01JF8Z7D...
        x-zeokeel-type: percent
      reason:
        type: string
        title: 折扣理由
        maxLength: 500
        x-zeokeel-id: fld_01JF8Z7E...
      stage:
        type: string
        title: 阶段
        oneOf:
          - {const: lead, title: 线索}
          - {const: requirement, title: 需求确认}
          - {const: quoting, title: 报价}
          - {const: negotiating, title: 谈判}
          - {const: won, title: 赢单}
          - {const: lost, title: 输单}
        x-zeokeel-id: fld_01JF8Z7F...
      lines_total:
        type: string
        title: 明细合计
        readOnly: true
        x-zeokeel-id: fld_01JF8Z7G...
        x-zeokeel-type: money
        x-zeokeel-scale: 2
        x-zeokeel-rollup:           # 跨对象汇总，见 5.5.6；sum 在新建时为 0
          relation: lines
          aggregate: sum
          field: subtotal
      total:
        type: string
        title: 成交金额
        readOnly: true
        x-zeokeel-id: fld_01JF8Z7H...
        x-zeokeel-type: money
        x-zeokeel-scale: 2
        x-zeokeel-formula: "self.lines_total * (1.0 - (has(self.discount) ? self.discount : 0.0))"
      contract_file:
        type: string
        format: uuid
        title: 合同扫描件
        x-zeokeel-id: fld_01JF8Z7J...
        x-zeokeel-type: file
        x-zeokeel-file:
          accept: [application/pdf]
          maxSize: 20MiB
      phone:
        type: string
        title: 联系电话
        maxLength: 32
        x-zeokeel-id: fld_01JF8Z7K...
        x-zeokeel-type: phone
        x-zeokeel-sensitive: true   # 敏感字段：读取时记录字段级审计；BI 视图中默认排除；历史中掩码
    x-zeokeel-validations:          # 对象级 CEL 规则，见 5.5.5
      - rule: "!has(self.discount) || self.discount <= 0.3 || (has(self.reason) && size(self.reason) > 0)"
        message: 折扣超过 30% 必须填写理由
        reason: FieldValueRequired
        fieldPath: .reason
      - rule: "self.customer == oldSelf.customer || oldSelf.stage == 'lead'"   # 状态转换规则：新建时不执行
        message: 线索阶段之后不能更换客户
        reason: FieldValueForbidden
        fieldPath: .customer
  relations:                       # 反向关系（has_many），不产生列
    lines:
      object: opportunity_line
      field: opportunity           # 对方对象中指向本对象的 ref 字段
      title: 商机明细
  stateMachine:
    field: stage
    initial: lead
    transitions:
      - name: qualify
        id: trn_01JF8Z8A...
        title: 确认需求
        from: [lead]
        to: requirement
      - name: quote
        id: trn_01JF8Z8B...
        title: 报价
        from: [requirement]
        to: quoting
        guard: "self.lines_total > 0.0"
        guardMessage: 报价前至少需要一条商机明细
      - name: win
        id: trn_01JF8Z8C...
        title: 赢单
        from: [quoting, negotiating]
        to: won
        requiredFields: [contract_file]
        approval:
          name: big_deal_approval
          when: "has(self.total) && self.total > 100000.0"
      - name: lose
        id: trn_01JF8Z8D...
        title: 输单
        from: ["*"]
        to: lost
        roles: [sales, sales_manager] # 与 Role 中授予 lose 的条目同时满足（交集）
        input:                     # 流转时额外输入的参数（JSON Schema），不存入本对象，可在流程中使用
          type: object
          required: [lost_reason]
          properties:
            lost_reason: {type: string, title: 输单原因, maxLength: 500}
  indexes:
    - id: idx_01JF8Z9A...
      fields: [customer, stage]
    - id: idx_01JF8Z9B...
      fields: [name]
      unique: true
  search:
    fields: [name]                 # 参与全文检索的字段（P1）
  capabilities:
    disabled: [bulk_delete]        # 不生成的能力：界面和 MCP 都没有
  mcp:
    tier: extended                 # core | extended | hidden，见第 10.9.1 节
    descriptions:
      query: 查询商机。按阶段筛选时使用 stage 字段，可选值见 schema
```

### 5.5.2 字段：标准关键字

字段就是 `spec.schema.properties` 中的一个属性。允许使用的 JSON Schema 关键字：

| 关键字 | 用途 |
|---|---|
| `type` | `string` / `number` / `integer` / `boolean` / `array` / `object`。必须给出 |
| `title` | 显示名。必须给出 |
| `description` | 字段说明，进入 MCP 工具描述 |
| `format` | `date`、`date-time`、`time`、`uuid`、`email`、`uri`。两端都做断言校验（见下）。`time` 的语义由平台重新定义为 `HH:MM:SS`（24 小时制，不带时区与小数秒），不是 JSON Schema 默认的 RFC 3339 full-time；后端在 `internal/jsonfmt`、前端在 ajv 中注册同一定义 |
| `enum` / `oneOf` + `const` + `title` | 枚举。需要显示名时必须用 `oneOf` 形式；`oneOf` 的每一项只允许 `const`、`title`、`description` |
| `minLength` `maxLength` `pattern` | 字符串约束。`pattern` 为 ECMA-262 正则，平台要求同时能被 Go RE2 编译；`minLength` 不能大于 `maxLength`，两者都不超过 10485760（第 5.16 节第 3 步） |
| `minimum` `maximum` `exclusiveMinimum` `exclusiveMaximum` `multipleOf` | 数值约束 |
| `minItems` `maxItems` `uniqueItems` `items` | 数组约束 |
| `default` | 默认值（常量）。新建记录时使用；新增字段时用于存量数据回填，并作为列的 DB DEFAULT（第 6.6.2 节）。必填且有默认值（含 `$me`、`$today` 等运行时默认值）的字段在新建时不必传值：create 的 inputSchema 不把它列为必填（第 10.4.3 节），未传时由写入管道第 7 步填充默认值，第 10 步再对合并后的记录校验必填（第 7.5 节） |
| `readOnly` | 只读：计算字段、汇总字段、自动编号必须为 `true` |
| `examples` | 示例值，进入 MCP 工具描述。平台自动生成的能力示例（第 10.1.1 节）优先取字段的第一个示例，因此带 `pattern` 时第一个示例必须满足 `pattern` 与 `minLength` / `maxLength`（第 5.16 节第 5 步）。字段带 `pattern` 而没有 `examples` 时：create 必填字段、流转 `requiredFields` 中的字段、流转参数与 `Action` 输入（5.9.1）的必填项由平台按 `pattern` 生成示例（字面量、字符类、`\d` `\w`、量词、分组与选择），无法生成时第 5 步报错，提示作者提供 `examples`；可选字段在示例中省略 |
| `required`（对象级） | 无条件必填：写入后的记录必须有值。有 `default` 的字段新建时可省略（见上） |

- **`format` 的断言：** JSON Schema 2020-12 中 `format` 默认只是注解。平台要求两端都把它当作断言：后端 `santhosh-tekuri/jsonschema` 编译时开启 `Compiler.AssertFormat()`；前端 ajv 加载 `ajv-formats`（第 2.3 节）。只断言上表列出的格式。
- **禁止使用**的关键字：`$ref`（跨文件引用）、`$dynamicRef`、`if/then/else`、`dependentSchemas`、`patternProperties`、`additionalProperties`（对象级固定为 `false`，由平台设置）。条件逻辑一律用 CEL 规则表达。
- **系统列**（第 4.7 节：`id`、`created_at`、`created_by`、`updated_at`、`updated_by`、`owner_id`、`row_version`、`deleted_at`、`deleted_by`）不在 `properties` 中声明（声明即校验失败，第 6.5 节），但可以在 CEL（如 `self.owner_id`）、视图、过滤、排序中按名引用。`_calc_rev` 不对 DSL 可见。

### 5.5.3 字段：平台扩展关键字

| 关键字 | 类型 | 说明 |
|---|---|---|
| `x-zeokeel-id` | string | 字段的稳定 ID（`fld_` 前缀）。保存草稿后必须存在 |
| `x-zeokeel-type` | string | 逻辑类型，决定存储和界面。见 5.5.4。省略时按 5.5.4 的推断规则推出；无法推出时必须给出 |
| `x-zeokeel-precision` / `x-zeokeel-scale` | int | decimal、money 的精度和小数位 |
| `x-zeokeel-ref` | object | 引用另一个记录：`object`（对象名）、`app`（跨应用时给出应用 key，P1）、`onDelete`（`restrict` 默认 / `setNull` / `cascade`）、`match`（级联选择，见下） |
| `x-zeokeel-file` | object | 附件约束：`accept`（MIME 列表）、`maxSize`（如 `20MiB`）。`multifile` 另有 `maxCount`（默认 20） |
| `x-zeokeel-formula` | string | 同行计算公式（CEL）。字段必须 `readOnly: true` |
| `x-zeokeel-lookup` | object | 带值（ADR-064）：`ref`（本对象的 ref 字段，或组成明细中的 `parent`）、`field`（目标字段）、`editable`（默认 `true`）。见下 |
| `x-zeokeel-rollup` | object | 跨对象汇总。见 5.5.6 |
| `x-zeokeel-autonumber` | object | 自动编号：`format`（如 `OPP-{yyyy}-{seq:6}`）、`reset`（`never` 默认 / `yearly` / `monthly`）。格式规则见下 |
| `x-zeokeel-sensitive` | bool | 敏感字段。P0 按原类型存储（不加密）；读取时写字段级审计（第 10.8 节）；BI 视图默认排除；变更历史中掩码（第 7.9 节）。字段级加密见 `x-zeokeel-encrypted` |
| `x-zeokeel-encrypted` | bool | P2（M5）：字段值以应用 DEK 加密存储，等值过滤经盲索引。只能与 `x-zeokeel-sensitive: true` 同时使用；适用类型与全部限制见 5.5.10 |
| `x-zeokeel-db` | object | 存储微调：`notNull: true`（数据库层强制非空；给已有对象新增该字段时必须同时给出 `default`，第 6.6.2 节）、`column`（禁止使用，物理列名一律等于字段名，保留此键仅为报错提示） |
| `x-zeokeel-validations` | array | 字段级 CEL 规则，结构同对象级（5.5.5）；其中 `self` 为该字段的值 |
| `x-zeokeel-ui` | object | 界面提示：`widget`（覆盖默认控件）、`placeholder`、`help`。设备控件（ADR-098）：`widget: scan`（扫码，用于 text、ref：移动端用浏览器 `BarcodeDetector` 识别二维码、Code 128、EAN-13，ref 字段按目标对象的记录 ID、自动编号字段、标题字段依次精确匹配；浏览器不支持时提示手工输入，桌面端为文本输入 / 记录选择）、`widget: location`（定位，用于 json，值为 `{lat, lng, accuracy, at, source: "gps"}`；可选 `location.maxAccuracy`（米，> 0），误差超出时提示重新定位；显示坐标、精度与 "在地图中打开" 外链）、`widget: camera`（拍照，用于 file、multifile：只接受图片，浏览器中压缩为长边 1920、JPEG 0.82 后上传，原图不上传；可选 `watermark: [time, user, location]` 在照片上绘制水印）。`location` 只能与 `widget: location`、`watermark` 只能与 `widget: camera` 同用，控件与类型不匹配时校验报错（第 5.16 节第 3 步）。`currency`（ADR-128）：`money` 字段的币种，ISO 4217 三位大写代码（如 `USD`），缺省 `CNY`；只用于显示（第 12.7 节），不做汇率换算；用于其他类型或格式不符时校验报错（第 3 步） |
| `x-zeokeel-titles` | object | 字段的多语言显示名：键为 BCP 47 语言标记，值为非空字符串；规则同 `metadata.titles`（5.3.1），缺省回落 `title`（ADR-052） |

**级联选择（`x-zeokeel-ref.match`，ADR-051）：** 录入时按表单中其他字段的值筛选可选的目标记录，例如选了客户后 "联系人" 只列出该客户的联系人：

```yaml
contact:
  type: string
  format: uuid
  title: 联系人
  x-zeokeel-ref:
    object: contact
    onDelete: setNull
    match:
      customer: customer        # <目标对象字段>: <本对象字段>：候选联系人的 customer 等于本记录的 customer
```

- `match` 的键是目标对象的字段，值是本对象的字段；多个键之间为 "且"。本对象字段在表单中没有值时，该条件不参与筛选。
- 校验（第 5.16 节第 5 步）：只适用于同应用的 `ref` / `multiref`（跨应用引用写出 `match` 即校验失败）；键、值都必须是已声明的字段（不能是系统列），不能是本字段自身，不能是 `multiref`、`multienum`、`json`、附件、富文本类字段；两侧逻辑类型必须相同，都是 `ref` 时必须引用同一个对象。
- 前端（第 12.3.4 节）：记录选择调用目标对象的 `query` 时，把每个条件作为 `{field: <键>, op: eq, value: <本对象字段的值>}` 加入过滤（与搜索条件 `and` 合并），过滤由后端查询编译器执行，权限照常生效；上游字段的值改变后，已选的值若不再满足条件（按同样的过滤查询不到）则清空。
- `match` 只约束录入时的候选范围，不是数据约束：写入管道不校验（经 MCP、导入写入的数据不受限制）；需要强制时另写校验或流程。

**带值（`x-zeokeel-lookup`，ADR-064）：** 选择关联记录后把目标字段的值拷贝到本字段，例如选物品后带出参考单价：

```yaml
unit_price:
  type: string
  x-zeokeel-type: money
  x-zeokeel-lookup: {ref: item, field: purchase_price}   # editable 默认 true
```

- 服务端在新建时、或更新且 `ref` 字段改变时拷贝，前提是本次请求没有显式给出该字段；值是快照，目标之后修改不回写。`editable: false` 时字段对用户只读。
- 前端在记录选择器拿到候选记录后预填（受用户读权限约束），拿不到时提示 "保存后带出"。
- 校验（第 5.16 节第 3、5 步）：不能用于计算字段（公式、汇总、自动编号）；`ref` 必须是本对象同应用的 `ref` 字段，或本对象是组成明细时写 `parent`；目标字段必须存在且不是敏感、加密字段；两侧逻辑类型相同（money 与 decimal、text 与 longtext 互通）。

**跨应用引用（`x-zeokeel-ref.app`，P1）：**

- 列类型为 uuid，**不建 FK**；`onDelete` 固定为不处理（不可配置，写出 `onDelete` 即校验失败）。
- 校验第 5 步只检查目标应用和对象存在；写入时不检查目标记录是否存在。
- `expand` 通过目标应用的 `<目标应用>.<对象>.get` 能力取数，以当前用户身份鉴权；无权读取时该引用展开为 `null`。
- 只适用于 `ref`（`multiref` 带 `app` 即校验失败）；`app` 等于本应用 key 时视为同应用引用。不支持 `<ref>.<目标字段>` 过滤（`invalid_input`）。细节见第 19 章。

**自动编号格式规则（校验第 5 步）：**

- 只允许占位符 `{yyyy}` `{yy}` `{mm}` `{dd}` `{seq:N}`（第 7.10 节）；其他 `{…}` 校验失败。
- 必须恰好包含一个 `{seq:N}`，`1 ≤ N ≤ 12`。
- `reset: yearly` 时必须包含 `{yyyy}` 或 `{yy}`；`reset: monthly` 时必须包含 `{yyyy}` 或 `{yy}`，并且包含 `{mm}`。否则重置后的编号会与唯一索引冲突。

### 5.5.4 逻辑类型、JSON 表示与存储

**这张表是 "数据写到哪里" 的唯一依据。** 迁移引擎按此生成列，查询编译器按此读写，MCP 和前端按 "JSON 表示" 收发数据。

| `x-zeokeel-type` | JSON Schema | JSON 表示 | PG 列类型 | CEL 中的类型 | 默认界面控件 |
|---|---|---|---|---|---|
| `text` | string | 字符串 | text | string | 单行输入 |
| `longtext` | string | 字符串 | text | string | 多行输入 |
| `richtext` | string | HTML 字符串（服务端清洗） | text | string | 富文本编辑器 |
| `integer` | integer | 数字 | bigint | int | 数字输入 |
| `decimal` | string | 十进制字符串 `"123.45"` | numeric(p,s) | double | 数字输入 |
| `money` | string | 十进制字符串 | numeric(p,s)，默认 (18,2) | double | 金额输入 |
| `percent` | number | 0–1 的小数 | numeric(9,6) | double | 百分比输入 |
| `boolean` | boolean | true/false | boolean | bool | 开关 |
| `date` | string, format=date | `YYYY-MM-DD` | date | timestamp（当日 00:00，应用时区） | 日期选择 |
| `datetime` | string, format=date-time | RFC 3339 | timestamptz | timestamp | 日期时间选择 |
| `time` | string, format=time | `HH:MM:SS` | time | string | 时间选择 |
| `enum` | string + oneOf | 选项值 | text | string | 下拉 |
| `multienum` | array of enum | 字符串数组 | text[] | list(string) | 多选 |
| `user` | string, format=uuid | 用户 ID | uuid | string | 人员选择 |
| `multiuser` | array of uuid | 用户 ID 数组 | uuid[] | list(string) | 人员多选 |
| `department` | string, format=uuid | 部门 ID | uuid | string | 部门选择 |
| `ref` | string, format=uuid | 记录 ID | uuid（同应用时带 FK） | string | 记录选择 |
| `multiref` | array of uuid | 记录 ID 数组 | 中间表 `m2m_<对象短码>_<字段短码>` | list(string) | 记录多选 |
| `file` | string, format=uuid | 文件 ID | uuid，FK → `app_<key>_sys.files` | string | 上传 |
| `multifile` | array of uuid | 文件 ID 数组 | 不建列、不建中间表；关联存于 `app_<key>_sys.file_link`（第 13.1.2 节） | list(string) | 多文件上传 |
| `email` | string, format=email | 字符串 | text | string | 邮箱输入 |
| `phone` | string | 字符串 | text | string | 电话输入 |
| `url` | string, format=uri | 字符串 | text | string | 链接输入 |
| `json` | object | JSON | jsonb | map | JSON 编辑器 |
| `autonumber` | string, readOnly | 字符串 | text + 唯一索引 | string | 只读 |

- **推断规则**（省略 `x-zeokeel-type` 时）：

| `type` + `format` / 其他关键字 | 推断结果 |
|---|---|
| `string` | `text` |
| `string` + `date` | `date` |
| `string` + `date-time` | `datetime` |
| `string` + `time` | `time` |
| `string` + `email` | `email` |
| `string` + `uri` | `url` |
| `string` + `uuid` + `x-zeokeel-ref` | `ref` |
| `string` + `uuid`，无 `x-zeokeel-ref` | 无法推断：必须显式给出 `x-zeokeel-type`（`user` / `department` / `file`），否则校验失败 |
| `string` + `oneOf` / `enum` | `enum` |
| `integer` | `integer` |
| `number` | `decimal(18,6)`。此时 JSON 表示为数字，服务端按数字字面量的原文解析为十进制（不经过 float64） |
| `boolean` | `boolean` |
| `array` | 无法推断：必须显式给出 `x-zeokeel-type` |
| `object` | `json` |

- **decimal 和 money 在 CEL 中是 double。** CEL 没有十进制类型。因此：校验和条件判断用 double 足够；`x-zeokeel-formula` 的结果写回时按字段 scale 做**银行家舍入**（half-even）；有效位数超过 15 位的金额不保证公式精确。**跨对象汇总（rollup）在 SQL 中用 numeric 计算，是精确的。** 需要精确计算的金额应当用 rollup，而不是 formula。

### 5.5.5 CEL 规则（`x-zeokeel-validations`）

结构参照 Kubernetes `x-kubernetes-validations`，平台增加 `when`，并要求 `message` 必填：

| 键 | 必须 | 说明 |
|---|---|---|
| `rule` | 是 | CEL 表达式，结果必须是 bool，`true` 表示通过 |
| `message` | 是 | 失败时的提示，面向用户和模型。（Kubernetes 中可选，平台要求必填） |
| `messageExpression` | 否 | CEL 表达式，结果为 string，作为动态提示；求值出错或结果为空字符串时使用 `message` |
| `reason` | 否 | 错误码：`FieldValueInvalid`（默认）、`FieldValueRequired`、`FieldValueForbidden`、`FieldValueDuplicate` |
| `fieldPath` | 否 | 错误归属的字段，如 `.reason`；省略时，对象级规则归属对象，字段级规则归属该字段 |
| `optionalOldSelf` | 否 | bool，默认 `false`。见下文状态转换规则 |
| `when` | 否 | 平台扩展：`create` / `update` / `always`（默认） |

**变量与求值：**

- 对象级规则：`self` 是写入后的记录，`oldSelf` 是写入前的记录。字段级规则：`self` 是该字段写入后的值，`oldSelf` 是写入前的值；字段级规则只在该字段有值（非 NULL）时执行。
- 记录中值为 NULL 的字段**不出现**在 `self` / `oldSelf` 中（5.15.1），判断是否有值必须用 `has(self.x)`。
- **状态转换规则**：引用了 `oldSelf` 的规则。
  - 默认（`optionalOldSelf: false`）：新建时**不执行**；更新时执行，`oldSelf` 是普通的 map（字段级规则中：旧值为 NULL 时不执行）。
  - `optionalOldSelf: true`：新建时也执行。此时 `oldSelf` 是 CEL optional 类型：新建时为 `optional.none()`，更新时为 `optional.of(<旧记录>)`。规则必须用 `oldSelf.hasValue()` 判断，用 `oldSelf.value()` 取值。例：`!oldSelf.hasValue() || self.amount >= oldSelf.value().amount`。
  - 未引用 `oldSelf` 的规则设置 `optionalOldSelf` 为校验错误；引用 `oldSelf`、未设置 `optionalOldSelf` 且 `when: create` 的规则永远不会执行，为校验错误。
- 规则因访问**值为空的字段**而求值出错时**跳过该规则**（视为通过）：对象级规则访问 `self` 中值为 NULL（因而不出现）的字段，或状态转换规则访问 `oldSelf` / `oldSelf.value()` 中旧值为 NULL 的字段。字段是否必须有值由 `required`（"必填"）单独检查，空的必填字段只报 "必填"，不叠加规则错误；可选字段为空时引用它的规则不报错。例：`self.original_value >= 0.0` 在 `original_value` 为空时不报错，无需写成 `!has(self.original_value) || …`。`user` 的缺失键（如没有主部门时的 `user.primaryDepartment`）、json 字段内部缺失的键不属于此类。
- 其他求值出错（例如类型错误、整数除以零、超出运行时成本上限）**视为失败**，返回该规则的 `message`，并在服务端日志中记录错误详情。引用模式中不存在的字段是编译错误，在发布时报告。
- 空字符串不是空值：服务端不把 `""` 归一化为 NULL，`""` 出现在 `self` 中、规则照常执行；但 `required` 把 `""` 视为未填（5.5.7）。前端表单把清空的输入提交为 NULL（第 12.3.3 节），因此前端即时校验把表单中的 `""` 当作空值。
- 写入管道在第 10 步执行全部规则（第 7.5 节），全部失败项一次性返回。
- 前端（cel-js）也执行这些规则做即时反馈，包括设置了 `optionalOldSelf: true` 的规则（前后端都执行）。cel-js 8.0.0 支持 optional 类型，条件是以 `new Environment({enableOptionalTypes: true})` 创建环境，且 `oldSelf` 声明为 `optional<dyn>`（声明为 `dyn` 时 `.value()` 报错）；`packages/cel` 按此声明 `oldSelf`（第 12.3.3 节）。

### 5.5.6 汇总（`x-zeokeel-rollup`）

| 键 | 必须 | 说明 |
|---|---|---|
| `relation` | 是 | `spec.relations` 中的反向关系名 |
| `aggregate` | 是 | `count` / `sum` / `min` / `max` / `avg` |
| `field` | `count` 以外必须 | 子对象中被汇总的字段 |
| `filter` | 否 | 子记录过滤条件，CEL 可翻译子集（第 8.6 节），变量为 `child`（子记录） |
| `mode` | 否 | `sync`（默认，唯一支持）/ `async`（P2，**暂不支持**：结构上保留枚举值，校验第 3 步报 `unsupported`「汇总 mode: async 暂不支持」，不静默按 sync 执行；ADR-473） |

- 在系统上下文中用 SQL 计算（不受当前用户行级权限影响），软删除的子记录不计入。
- `count`、`sum` 的汇总字段在新建记录时为 0（无子记录时也为 0）；`min`、`max`、`avg` 无子记录时为 NULL（在 CEL 中不出现）。
- 汇总更新后，依赖该汇总字段的公式在同一事务中重算（第 7.7 节）。
- 汇总之间可以嵌套，最多 3 层；汇总依赖环和层数在校验第 7 步检查。
- 组成写（5.5.11）与过账期间，汇总延迟到明细（或过账目标）全部写完后一次刷新，只重算涉及的父记录（ADR-061、ADR-065）。

### 5.5.7 状态机（`spec.stateMachine`）

| 键 | 说明 |
|---|---|
| `field` | 状态字段名。必须是 `enum` 类型 |
| `initial` | 新建记录的初始状态 |
| `transitions[].name` | 流转名，生成能力 `<app>.<object>.<name>`。不得使用第 00 章 "保留名" 表中的生成动词（`query` `get` `create` `update` `assign` `delete` 等），不得与同一对象的对象级 `Action` 同名 |
| `transitions[].id` | 稳定 ID（`trn_` 前缀） |
| `transitions[].title` | 显示名（按钮文字） |
| `transitions[].from` | 允许的起始状态列表；`"*"` 表示除 `to` 以外的所有状态 |
| `transitions[].to` | 目标状态 |
| `transitions[].guard` | CEL 守卫条件，`false` 或求值出错时拒绝 |
| `transitions[].guardMessage` | 守卫失败时的提示。有 `guard` 时必须提供 |
| `transitions[].requiredFields` | 流转时必须有值（非 NULL；字符串非空；数组非空）的字段 |
| `transitions[].input` | 流转参数的 JSON Schema（关键字限制同 5.5.2）；在 `guard`、`approval.when`、事件 `data.input` 中可用 |
| `transitions[].approval` | 需要审批：`name`（`Approval` 资源名）、`when`（CEL，省略表示总是需要；求值出错时视为需要审批） |
| `transitions[].roles` | 可执行此流转的角色名列表。与 `Role` 中授予该流转名的权限条目（第 8.8 节）**同时满足**（交集）；省略表示不额外限制 |

**规则：** 状态字段不出现在 `create` / `update` 能力的输入中。新建时取 `initial`，之后只能通过流转修改。

### 5.5.8 索引（`spec.indexes`）

| 键 | 说明 |
|---|---|
| `id` | 稳定 ID，前缀 `idx_` |
| `fields` | 字段名列表，顺序有意义 |
| `unique` | 是否唯一。唯一索引一律带 `WHERE deleted_at IS NULL` |
| `nullsNotDistinct` | 只用于唯一索引：NULL 视为相等（PostgreSQL `NULLS NOT DISTINCT`），用于含可空列的过账 key（如批次号） |

`ref` 字段自动建索引，不需要声明。

### 5.5.9 对象级其他键

| 键 | 说明 |
|---|---|
| `titleField` | 记录显示名字段。必须 |
| `relations` | 反向关系 |
| `search.fields` | 参与全文检索的字段（P1，第 13.2 节）；省略 `search` 时以标题字段与自动编号字段兜底，`fields: []` 表示不检索（ADR-103） |
| `capabilities.disabled` | 不生成的能力：取值为第 10.4.1 节的生成动词（`create` `update` `assign` `delete` `restore` `history` `share` `unshare` `shares` `bulk_update` `bulk_transition` `bulk_delete` `import` `export` `aggregate`）。被禁用的能力**界面和 MCP 都没有**。`query`、`get` 不能禁用（列表与详情依赖它们）；`share`、`unshare`、`shares` 必须同时禁用或同时保留 |
| `mcp.tier` | 该对象的能力在渐进式披露中的层级：`core` / `extended`（默认）/ `hidden`。语义见第 10.4.1、10.9.1 节：`hidden` 表示该对象的全部能力**只在界面可用**（不在 `tools/list` 中，`catalog_search` 也不返回）；设为 `hidden` 在发布时记入审计 |
| `mcp.descriptions` | 覆盖生成能力的描述，键为生成动词或流转名 |
| `mcp.names` | 覆盖生成能力的 MCP 工具名（名称过长或冲突时必须提供，第 10.2 节） |
| `history` | 是否记录字段级变更历史，默认继承 `Application.spec.recordHistory.enabled` |
| `bi.includeSensitive` | P1：在 BI 视图中仍然包含的敏感字段名列表（第 6.18 节）；默认空 |
| `company`（M5，ADR-095） | 记录所属公司：`{field: <department 字段>, default?: primary \| none}`。`default: primary`（默认）时新建记录未给出该字段则取创建者的主公司；该字段的值必须是公司部门（第 7.5 节）。声明后角色可用 `rows: [{scope: company}]`（第 8.5 节） |
| `sla`（M5，ADR-091） | 服务时限（如首次响应、解决时限），按工作日历计时，见 5.5.13 |

注意区分：`capabilities.disabled` 是 "不存在"；`mcp.tier: hidden` 是 "存在但只在界面"。旧键 `mcp.hidden` 出现时校验失败，提示改用 `capabilities.disabled`。

### 5.5.10 敏感字段加密与盲索引（P2，M5）

`x-zeokeel-encrypted: true` 的字段在数据库中只存密文，数据库备份或只读访问数据库的人看不到明文；平台以应用 DEK 解密后按正常字段返回。它是 `x-zeokeel-sensitive` 的加强：`x-zeokeel-sensitive` 的全部规则（字段级读审计、BI 排除、历史掩码、审计与日志脱敏，第 16.3 节）照常适用。威胁模型只针对**读取**数据库的人（备份泄露、DBA 只读查询）；能写数据库的人可以在行之间搬移密文，这一点不防（密文不绑定行与字段）。

**DSL 校验（第 5.16 节第 5 步）：**

| 规则 | 失败时 |
|---|---|
| 必须同时 `x-zeokeel-sensitive: true` | 校验失败 |
| 逻辑类型只能是 `text`、`longtext`、`email`、`phone`、`url` | 校验失败（其他类型的值域太小，盲索引可被枚举，且排序、范围过滤是这些类型的主要用途） |
| 不能是计算字段（`x-zeokeel-formula`、`x-zeokeel-rollup`、`x-zeokeel-autonumber`），不能有 `default` | 校验失败 |
| 不能出现在 `spec.indexes`（含 `unique`）、`search.fields`、`titleField`、`bi.includeSensitive`、`stateMachine.field` 中 | 校验失败 |
| 只能在**新增字段**时开启；已有字段增加或去掉 `x-zeokeel-encrypted`、修改加密字段的逻辑类型 | 迁移差异生成不支持的操作，发布被阻止（需要与当前版本比较），提示新建字段后用 `bulk_update` 迁移数据再删除旧字段（M5 不做存量数据的加密回填） |

`x-zeokeel-validations`、`pattern`、`maxLength` 等在写入管道中对明文求值，不受影响；RLS 行谓词、`Role` 的行过滤（`rows.filter`）、CEL 中对加密字段的引用在 SQL 中无法求值，因此**禁止**在行谓词、汇总过滤与其他需要翻译成 SQL 的表达式中引用加密字段（校验失败）。审批条件——流转的 `approval.when`、`Approval` 步骤的 `when` 与审批人表达式（`managerOf`、`departmentLeaderOf`、`expr`）——同样**禁止**引用加密字段（校验失败）：审批实例保存的记录快照中加密字段为 `"***"`，条件会得到错误的结果。

**存储（第 5.5.4 节表的例外）：**

| 列 | 类型 | 内容 |
|---|---|---|
| `<字段 api_name>` | text | 密文串，格式同第 4.4 节：`v1:dek_app_<key>:<nonce>:<ciphertext>`；明文是字段值的 UTF-8 字节（JSON 字符串去掉引号后的内容）；值为 null 时为 NULL |
| `_bidx_<字段短码>` | bytea | 盲索引：`HMAC-SHA256(平台签名密钥, "sensitive_bidx" ‖ ":" ‖ 字段稳定 ID ‖ ":" ‖ 字段值)`（第 4.4 节用途 `sensitive_bidx`），32 字节；值为 null 时为 NULL。普通索引 `bx_<对象短码>_<字段短码>`（`WHERE deleted_at IS NULL`），由迁移引擎随列一起创建（第 6.4 节） |

- 每个字段每次写入使用新的随机 nonce，相同明文的密文不同；盲索引对相同明文相同（等值查询因此可行），以字段稳定 ID 区分字段，同一值在不同字段中的盲索引不同。字段改名不影响密文与盲索引。
- 盲索引的输入是写入管道第 4 步（类型强制与规范化）之后的值，比较是精确的（区分大小写，与未加密的 `eq` 一致）。
- 应用 DEK 为 `dek_app_<key>`（用途 `app_fields`，第 4.4 节），首次发布含加密字段的 DSL 时生成（schema 服务在发布前调用 `DataKeyEnsurer`，幂等）。密钥在发布事务之外生成：发布失败或回滚时留下的 DEK 无害，下次发布直接复用。应用 DEK 不轮换（第 4.4 节）。

**读写与查询：**

| 环节 | 规则 |
|---|---|
| 写入管道（第 7.5 节） | 第 4 步之后、生成 SQL 之前加密：列值替换为密文，同时写 `_bidx_` 列；`null` 两列都写 NULL。变更历史中保存 `"***"`（不受 `history.mask_sensitive` 影响，加密字段的历史一律掩码） |
| 事件、幂等结果、确认结果 | outbox 事件的 `record` 与 `changes` 中加密字段一律为 `"***"`（null 保持 null）；写能力的结果（幂等表 `result`、确认结果）只含 `id`、`row_version` 等，不含字段值。流转审批保存的记录快照同样为 `"***"`。流程需要明文时用 `<app>.<object>.get` 等能力读取记录（有权限检查）；审计、历史同样为 `"***"` |
| 后台任务（批量、导出，第 7.11、7.12 节） | 入队前把 `filter` 中对加密字段的等值值（`eq` / `ne` / `in` / `nin`）与 `bulk_update` 的 `values` 换成密文（应用 DEK），执行时解密后照常编译；`platform.job.payload` 不含明文 |
| 删除与从回收站恢复（第 6.5、6.12 节） | 删除字段时密文列照常进回收站，`_bidx_` 列直接删除（可由密文重算）。恢复字段时重建 `_bidx_` 列与索引，发布后由回填步骤 `backfill_bidx` 读取密文、解密、重算写回（按主键分页；只写仍为空且密文未变的行；解密失败的行记日志后跳过）；回填完成前按该字段的等值过滤可能漏掉存量行。恢复对象时表整体移回，盲索引列随表保留 |
| 读取（query / get / export / 流程与审批取数） | 查询编译器照常选出该列；解码第 5 步对密文解密后按字段 JSON 表示返回。解密失败（密文损坏、DEK 缺失）时该字段返回 `null` 并记错误日志（不含密文），不使整条记录失败 |
| 过滤（第 7.2.1 节） | 只允许 `eq`、`ne`、`in`、`nin`、`is_null`；前四者改写为对 `_bidx_` 列的比较（值先按字段类型规范化后计算盲索引），`ne` / `nin` 保持未加密时的 NULL 语义（`IS DISTINCT FROM` / `IS NULL OR <> ALL`）；`is_null` 直接作用于密文列。其他操作符返回 `invalid_input`（"加密字段只支持等值过滤"） |
| 排序、聚合（`groupBy`、`sum` 等）、全文检索、跨对象过滤的目标字段为其他操作符 | `invalid_input` |
| BI 视图（第 6.18 节） | 一律排除（不能出现在 `bi.includeSensitive` 中）；只读 SQL 工具因此也读不到 |
| 导出 / 导入（第 7.11 节） | 导出写明文（导出本身是有审计的读取）；导入按写入管道加密 |
| 应用导出导入（`platform.app.export` / `import`） | 导出包中为明文；导入到新部署时用目标部署的应用 DEK 重新加密并重算盲索引 |

**实现接口：** 纯函数在 `internal/data/sensitive`（加密、解密、盲索引、过滤条件改写），通过调用方定义的接口使用 `crypto.Keyring`（加解密）与 `crypto.Signer`（盲索引），由 `cmd/zeokeel` 注入。

### 5.5.11 组成关系（主从单据，M5 起，ADR-060、ADR-061）

明细仍是普通 `Object`（独立的表与能力）；父对象在 `spec.relations.<名>` 上声明 `composition: true`，父与明细即可在一次 create / update / 流转中原子保存：

```yaml
# 父对象 stock_in
relations:
  lines:
    object: stock_in_line
    field: stock_in              # 明细上指向父的 ref，必须 onDelete: cascade
    title: 入库明细
    composition: true
    minItems: 1                  # 默认 0
    maxItems: 200                # 默认 200，上限 1000
    editableWhen: "self.status == 'draft'"   # 父记录满足时才能改明细（CEL，self 为父）
    orderBy: [created_at]        # 明细显示与摘要的顺序
```

- 父的 create / update 能力输入嵌入明细数组（关系名为键），update 的明细项带 `id` 表示修改、带 `_delete: true` 表示删除，不带 `id` 为新增；明细字段错误的路径为 `<关系名>[i].<字段>`。
- 明细的读权限等于父的读权限，写权限等于父的 `update`（再叠加父审批锁与 `editableWhen`）；父删除时级联软删明细，恢复时一并恢复（第 7、8 章）。
- 表单中 `scope: "#/properties/<关系名>"` 渲染为明细子表（5.10）。
- 校验（第 5.16 节）：`minItems ≤ maxItems ≤ 1000`；`minItems` / `maxItems` / `editableWhen` / `orderBy` 只用于组成关系；关系名不能与字段同名；明细的 ref 必须 `onDelete: cascade`；一个明细对象只能属于一个组成关系；最多两层（明细不能再有组成关系）；明细不能有状态机；`Role` 中针对明细对象的条目不能写 `rows`（权限由父派生，只能设置 `fields`）；`orderBy` 字段存在。

### 5.5.12 对象级约束（`spec.constraints`，M5 起，ADR-063）

```yaml
constraints:
  - name: non_negative
    rule: "self.qty >= 0 || ref.warehouse.allow_negative"
    message: 库存不足
    messageExpression: "'库存不足：' + ref.item.name + ' 仅剩 ' + string(oldSelf.qty)"
```

- 与 `x-zeokeel-validations` 的区别：可用跨对象变量 `ref` / `children` / `parent`（5.15.1）；除记录自身写入外，在汇总改动该记录、过账加减或新建该记录、转换回写之后都会重跑，在已持有行锁的那一行上求值，因此能保证 "库存不为负"、"预算不超支" 这类不变式在并发下成立。
- 变量：`self`、`oldSelf`（新建时等于 `self`）、`now`、`ref`、`children`、`parent`；不含 `user`。求值出错（含访问空字段）视为违反。
- 失败返回 422 `rule_violated`，消息取 `messageExpression`（求值出错时用 `message`），整个写入回滚。发布时不回溯检查存量数据。
- 校验：`name` 为 api_name 且对象内唯一；`message` 与 `messageExpression` 至少一个；`rule` 结果为 bool，`messageExpression` 结果为 string。

### 5.5.13 服务时限（`spec.sla`，M5 起，ADR-091）

```yaml
spec:
  sla:
    - name: resolve                  # api_name，对象内唯一；每个对象最多 5 个
      title: 解决时限
      calendar: support              # 可选：平台工作日历名；默认 Application.spec.calendar，再默认 default
      start: "true"                  # 可选，CEL bool：何时开始计时（默认创建即开始）
      pause: "self.status == 'waiting_customer'"   # 可选，CEL bool：为真时暂停（不计时）
      stop: "self.status in ['resolved', 'closed']" # 必须，CEL bool：为真时停止
      target: "self.priority == 'p1' ? duration('4h') : duration('16h')"  # 必须，CEL duration：工作时长目标
      warnBefore: 1h                 # 可选：到期前多久预警（Go duration 格式）
      fields: {due: resolve_due, state: resolve_sla}  # 可选写回字段
      onWarn: {notify: {toField: assignee}}
      onBreach: {notify: {toField: assignee, toRole: supervisor}}
```

- 表达式的变量为 `self`、`user`（系统用户）、`now`；`target` 的结果必须是 duration（校验第 6 步）。表达式可以使用工作日函数（5.15.2）。
- `target` 是**工作时长**：只在日历的工作时段内计时，节假日不计，调休上班日计入。
- 写回字段：`fields.due` 必须是 `datetime` 字段，写入截止时间（暂停或停止后清空 / 保持最后的值）；`fields.state` 必须是 `enum` 字段，取值至少包含 `running`、`paused`、`met`、`breached`。写回字段不能是公式或汇总字段，不能被另一个 SLA 写回，且对所有角色只读（Schema `readOnly`，或每个可创建 / 修改本对象的角色都在 `fields.readOnly` / `deny` 中列出它）。写回经系统身份进行（第 11.12 节），变更历史 action 为 `sla`；写回不递增 `row_version`、不更新 `updated_at`（与汇总字段相同，ADR-101），用户正在编辑的表单与流程中持有的版本号不因计时变化而失效。
- `onWarn` / `onBreach.notify`：`toField` 为本对象的 `user` / `multiuser` 字段，`toRole` 为本应用的角色名；两者都给出时通知并集。通知类别为 `sla`（站内，并按接收人偏好推送 IM，ADR-093）。
- 事件：开始计时后，达成时发 `com.zeokeel.sla.met`，到预警时刻发 `sla.warning`，超时发 `sla.breached`（5.7.2）；`Workflow` 可以订阅它们做升级、改派。
- 详情页显示各时限的状态、剩余工作时间与截止时间（第 12 章，`<app>.sla.get`）。

## 5.6 `Role`

```yaml
apiVersion: zeokeel.com/v1
kind: Role
metadata:
  name: sales
  id: rol_01JF...
  title: 销售
spec:
  permissions:
    - objects: [customer, opportunity, opportunity_line]
      actions: [read, create, update]        # read | create | update | delete | restore | assign | export | history | share | <流转名> | <动作名> | "*"
      rows:                                  # 数据范围，多项之间为"或"
        - scope: owner                       # 自己负责的
        - scope: subordinates                # 下属负责的（汇报关系闭包表）
        - scope: department                  # 本部门及下级部门成员负责的
        - {scope: departmentField, field: cost_department, includeChildren: true}   # 记录上的部门属于本部门或下级（ADR-077）
      fields:
        deny: [phone]                        # 不可读的字段
        readOnly: [amount]                   # 可读不可写的字段
    - objects: [customer]
      actions: [read, assign]                # 公海：可以查看并领取无负责人的客户（assign 给自己）
      rows:
        - filter: "!has(self.owner_id)"      # CEL 可翻译子集（第 8.6 节）
    - objects: [opportunity]
      actions: [win, lose]
      rows:
        - scope: owner
      when: "!has(self.discount) || self.discount <= 0.2 || user.hasRole('sales_manager')"   # 动作级条件（内存中求值）
  appActions: [calc_forecast]                # 可执行的应用级 Action 名（无数据范围）
  members:                                   # 默认成员（导入应用时使用）；实际成员存在 role_binding 表中
    departments: []
    groups: []
```

| 键 | 说明 |
|---|---|
| `permissions[]` | 权限条目：`objects`、`actions`、`rows`、`fields.deny`、`fields.readOnly`、`when`，语义见第 8.4–8.8 节 |
| `permissions[].actions` | 与第 8.4 节一致：`read` `create` `update` `delete` `restore` `assign` `export` `history` `share`，流转名，对象级 `Action` 名，或 `"*"` |
| `appActions` | 本角色可执行的应用级 `Action`（`spec.object` 省略的动作）名列表，或 `"*"`；应用级动作没有记录，因此没有 `rows` |
| `scopedByDepartment` | `true` 时为按部门授予的角色（ADR-071，如 "各部门经理" 只建一个角色）：`<app>.role.bind` 必须选择适用部门（可含下级），`department` / `departmentField` 数据范围按绑定的部门计算（第 8.3、8.5 节） |
| `permissions[].rows[]` | `scope`：`all` `owner` `subordinates` `department` `created_by_me` `field`（`field: <user / multiuser 字段>`）`departmentField`（`field: <department 字段>`，`includeChildren: true` 时含下级部门，ADR-077）`company`（M5，ADR-095：记录的公司字段属于用户的公司，`includeSubsidiaries` 默认 `true` 含下属公司；对象必须声明 `spec.company`）；或 `filter: <CEL 可翻译子集>`。`includeChildren` 只能用于 `departmentField`，`includeSubsidiaries` 只能用于 `company`（第 8.5 节） |
| `default` | 可选，`true` 表示 "新成员通常给这个角色"（如 "员工"）：角色与成员页默认选中它（ADR-231）。至多一个角色可标记，多个时为错误 `duplicate_default_role`；不自动授予任何人 |
| `members` | 默认成员：`departments`（部门编码列表，含下级部门的成员）、`groups`（用户组编码列表）。只在从模板新建或导入应用时写入 `role_binding`；之后的成员变更通过 `<app>.role.bind` / `unbind`，不回写 DSL。不支持按用户列出（用户 ID 不可跨部署移植） |

- 角色名 `admin` 保留给内置应用负责人角色（稳定 ID 为保留常量 `rol_admin`，第 8.3 节），DSL 中不得定义。`developer`、`biz_admin` 是内置应用开发者、业务管理员的保留名：DSL 定义同名角色时为警告 `reserved_role_name`（不阻止发布；按名称引用时指 DSL 角色，内置角色只能按 ID 引用，第 8.3.1 节，ADR-228）。稳定 ID `rol_developer`、`rol_biz_admin` 与 `rol_admin` 一样是保留常量，DSL 不得使用。
- 记录无负责人时 `owner_id` 为 NULL，在 CEL 中不出现，因此 "公海" 条件写作 `!has(self.owner_id)`，不能写 `self.owner_id == null`（5.15.1）。

完整语义见第 8 章。

## 5.7 `Workflow`（Open Workflow 1.1）

`spec` 就是一份完整的 Open Workflow 1.1.0 文档（也接受 `document.dsl` 为 1.0.x 的文档），平台增加以下约定：

1. **表达式语言使用 CEL**：`evaluate.language: cel`（必须写明）。规范要求运行时必须支持默认的 jq 表达式语言；平台只支持 CEL，因此是规范的**受限子集实现**，不声称完全符合规范。`evaluate.mode` 只支持 `strict`（默认）。`${ … }` 内写 CEL。
2. **表达式变量**：CEL 标识符不能含 `$`，规范的运行时参数映射为同名、去掉 `$` 的变量：`context`、`input`、`output`、`workflow`、`task`、`runtime`（不提供 `$secrets`、`$authorization`）。平台另外提供扩展变量 `event`、`user`、`now`（5.15.1）。`event` 是触发事件的 CloudEvents 信封，等价于 `schedule.read: envelope` 时的 `workflow.input[0]`；非事件触发时不存在。
   - **循环与捕获变量**：`for` 的 `each`（默认 `item`）与 `at`（默认 `index`）以及 `try.catch` 的 `as`（默认 `error`）不是独立的 CEL 变量，而是作为 `task` 的成员暴露：`task.item`、`task.index`、`task.error`（使用自定义名称时为 `task.<名称>`）。它们对 `for.do` / `catch.do` 内的全部任务可见；嵌套 `for` 时内层同名变量覆盖外层。
3. **调用平台能力**：使用规范的默认目录（default catalog）函数形式 `call: zeokeel:1.0.0@default`，`with.capability` 为能力 ID，`with.args` 为参数。为简洁也接受简写 `call: zeokeel`，保存时规范化为完整形式。调用规则：
   - 以 `ChannelWorkflow` 调用（第 10.1.1 节），身份由 `run-as` 决定（下文）；
   - 调用需要人工确认的能力时返回 `confirmation_unavailable`，该任务 faulted（可被 `try` 捕获）；
   - 按**当前**注册表快照调用，参数按当前 Schema 校验，失败时任务 faulted，流程错误带能力返回的字段级错误（`fields`）；保存时还按目标能力的 inputSchema 检查参数（ADR-505，见 5.16 第 5 步），测试版拦截跨应用与平台 mutation 前同样校验参数；
   - 被调用能力必须是 `Kind = query`，或 `Idempotent = true`（第 10.1.1 节），否则校验失败；mutation / job 调用自动带幂等键，算法见第 11.4.2 节；
   - 以 `system` 身份运行的流程只能调用本应用（`<本应用 key>.*`）的能力与 `platform.notification.send`，`with.capability` 为写死的其他能力 ID 时校验失败，运行时计算出的能力 ID 由 registry 返回 `forbidden`（第 11.4.2 节）；
   - 只能调用 `Expose.MCP = true` 的能力（`Tier = hidden` 的能力不可调用，第 10.9.1 节）。
4. **文档标识**：`document.namespace` 必须等于应用 key；`document.name` 必须等于 `metadata.name` 中的 `_` 替换为 `-` 后的结果（规范要求 `name` 只含小写字母、数字、`-`）；`document.version` 为语义化版本号。
5. **事件过滤**：`schedule.on` 与 `listen` 的事件过滤只支持对 CloudEvents 属性与 `data` 的**相等 / 子集匹配**；规范允许的正则匹配、运行时表达式匹配以及 `correlate` 不支持，出现时校验失败（第 11.3 节）判定方法：`with` 中任何位置出现 `${ … }` 即为运行时表达式匹配；CloudEvents 上下文属性（`data` 以外的键）的字符串值含正则元字符 `^ $ * + ? ( ) [ ] { } | \` 之一即视为正则匹配（平台事件的 `type`、`source`、`subject` 都不含这些字符）；`data` 中的值一律按字面量相等比较，不做正则判定。
6. **strict 模式的表达式写法**：任务的 `if`、`switch` 分支与 `catch` 的 `when` / `exceptWhen`、`for.in`，以及字符串形式的 `input.from`、`output.as`、`export.as` 只能是运行时表达式，必须写成 `${ … }`，否则校验失败。`for.each` / `for.at` / `catch.as` 不能使用 `task` 的保留名（第 11.4.2 节）。

```yaml
apiVersion: zeokeel.com/v1
kind: Workflow
metadata:
  name: on_opportunity_won
  id: flw_01JF...
  title: 赢单后创建合同并通知财务
spec:
  document:
    dsl: '1.1.0'
    namespace: crm
    name: on-opportunity-won
    version: '1.0.0'
  evaluate:
    language: cel
  schedule:
    on:
      one:
        with:
          type: com.zeokeel.record.transitioned  # CloudEvents type
          subject: crm/opportunity                 # 应用 key/对象名
          data:
            transition: win
  do:
    - createContract:
        call: zeokeel:1.0.0@default
        with:
          capability: crm.contract.create
          args:
            opportunity: ${ event.data.record.id }
            customer: ${ event.data.record.customer }
    - notifyFinance:
        call: zeokeel:1.0.0@default
        with:
          capability: platform.notification.send
          args:
            toRole: crm/finance
            title: ${ "赢单通知：" + event.data.record.name }
```

示例中引用的 `id`、`customer`、`name` 都是必填字段，因此在 `event.data.record` 中一定存在；引用可能为 NULL 的字段时必须先用 `has()` 判断。

### 5.7.1 平台支持的 Open Workflow 子集

| 任务类型 | MVP | 说明 |
|---|---|---|
| `do`（顺序） | 是 | |
| `set` | 是 | |
| `switch` | 是 | |
| `for` | 是 | 单次最多 1000 次迭代 |
| `try` / `retry` | 是 | |
| `raise` | 是 | |
| `wait` | 是 | 持久化定时器 |
| `emit` | 是 | 发出 CloudEvents（平台内部事件总线） |
| `listen` | 是 | 等待事件，用于对接审批 |
| `call: zeokeel:1.0.0@default` | 是 | 平台扩展（规范的默认目录函数）：调用能力。简写 `call: zeokeel` |
| `call: http` | P1 | 只能调用 `Connector` 中声明的地址 |
| `run: script` | P1 | 只能运行 `Script` 资源（JavaScript，goja）：`run.script.language: javascript`，`source.endpoint: script:<Script 名>`（不允许 `code` 内联），`arguments` 为 `main` 的 `input`（省略时为任务输入），返回值为任务输出；详见 11.4.2。P0 中 `Script` 只能由 `Action.run.script` 运行（5.9） |
| `run: workflow` | P1 | 子流程 |
| `fork` | P1 | |
| `call: mcp` | P2 | Open Workflow 1.0.2 起新增（1.1.0 正式版包含）：只能调用已登记的外部 MCP 服务（第 10.14.7 节）；只支持 `tools/call`、`tools/list` 与 `transport.http`（不允许 `headers`）；`run-as: system` 的流程不能使用（校验失败）；幂等键按第 11.4.2 节 |
| `call: grpc` / `openapi` / `asyncapi` / `a2a`、`run: container` / `shell` | 不支持 | 校验时报错（`a2a` 是 1.0.2 起的标准调用，平台不实现） |
| 事件消费策略 `all` / `until`（`schedule.on`、`listen.to`）、`for` 任务的 `while` | 不支持 | 执行器不实现；校验时报 "尚未支持"（`unsupported`）。事件消费只支持 `one` 与 `any` |

- 触发方式：`schedule.on`（事件触发）、`schedule.cron`（定时，恰好 5 个字段，按应用时区，第 11.6 节）、或被 `Action` / 其他流程调用。
- 流程以**系统身份**或**触发者身份**运行，由 `metadata.annotations["zeokeel.com/run-as"]` 指定：`system`（默认，内置 `system` 用户）或 `initiator`。被 `Action` 调用时一律以调用者身份运行（忽略该注解），动作不能借流程提升权限。
- **被 `Action.run.workflow` 调用的流程**在调用请求内同步执行：禁止包含 `wait`、`listen`、`call: http`（存在引用它的 `Action` 时校验失败）；执行超时 10 秒，超时返回 `unavailable`。
- 平台使用 Open Workflow 的官方 Go SDK（v4.1.0）解析和校验文档，执行器由平台实现（第 11 章）。

### 5.7.2 平台事件（CloudEvents 1.0.2）

| type | subject | data |
|---|---|---|
| `com.zeokeel.record.created` | `<key>/<object>` | `{record, actor}` |
| `com.zeokeel.record.updated` | `<key>/<object>` | `{record, changes, actor}` |
| `com.zeokeel.record.deleted` | `<key>/<object>` | `{record, actor}` |
| `com.zeokeel.record.restored` | `<key>/<object>` | `{record, actor}` |
| `com.zeokeel.record.transitioned` | `<key>/<object>` | `{record, transition, from, to, input, actor}` |
| `com.zeokeel.approval.requested` | `<key>/<approval>` | `{instanceId, record, initiator}` |
| `com.zeokeel.approval.completed` | `<key>/<approval>` | `{instanceId, record, initiator, result: approved \| rejected \| withdrawn}` |
| `com.zeokeel.schedule.fired` | `<key>/<workflow>` | `{scheduledAt}` |
| `com.zeokeel.inbound.received` | `<key>/<inbound>` | `{inbound, request, receivedAt}`（`Inbound` 的 `emit` 模式，5.20；`request` 同 5.20 的 CEL 变量） |
| `com.zeokeel.sla.warning` / `sla.breached` / `sla.met` | `<key>/<object>` | `{sla, title, object, record: {id, title}, dueAt, elapsedSeconds, targetSeconds}`（服务时限，5.5.13、第 11.12 节） |

- `<key>` 为应用 key。`source` 一律为 `zeokeel://<部署 ID>/<key>`（部署 ID 见第 00 章术语表），`id` 为 UUIDv7，`time` 为事件时间。
- 审批事件的 `initiator` 为发起人用户 ID（字符串）；能力型审批（第 10.6.4 节）没有关联记录，`record` 不出现。
- `assign`（负责人变更）产生 `com.zeokeel.record.updated`，`changes` 中包含 `owner_id`。
- 记录事件的 `data.record` 是写入后的完整记录（值为 NULL 的字段不出现，5.15.1），始终包含 `id` 与 `row_version`；订阅者据 `row_version` 丢弃过期事件（第 11.3 节）。`deleted` 的 `record` 为删除前的记录。
- 平台使用的 CloudEvents 扩展属性（名称按 CloudEvents 规则只用小写字母与数字）：

| 扩展属性 | 类型 | 含义 |
|---|---|---|
| `zeokeeldepth` | integer | 流程链深度：由流程（`ChannelWorkflow`）发起的能力调用产生的事件带 "发起流程的深度 + 1"，用户直接操作产生的事件不带（视为 0）；达到上限时不再触发流程（第 11.4.3 节） |
| `zeokeelnoautomation` | boolean | 只在为 `true` 时出现：导入时选择 "不触发自动化"（第 7.12 节）产生的记录事件。outbox 分发器不为它生成 `workflow.trigger:*` 与 `workflow.listen` 任务（不触发、不唤醒流程）；`search.index`、`notify`、Webhook 等其他订阅者照常处理 |

## 5.8 `Approval`

审批是人工任务，公开标准（BPMN 除外）都没有覆盖，因此自定义。审批与流程之间通过 5.7.2 的事件对接。

```yaml
apiVersion: zeokeel.com/v1
kind: Approval
metadata:
  name: big_deal_approval
  id: apv_01JF...
  title: 大额商机审批
spec:
  object: opportunity
  steps:
    - name: director
      title: 销售总监
      assignees:
        - managerOf: self.owner_id         # 负责人的直属上级
      mode: single                         # single | all（会签）| any（或签）
    - name: finance
      title: 财务
      assignees:
        - role: finance
      mode: any
    - name: vp
      title: VP
      when: "has(self.total) && self.total > 1000000.0"
      assignees:
        - role: vp
      mode: any
  onReject: back_to_initiator              # back_to_initiator | back_to_previous | terminate
  allowWithdraw: true
  timeout:                                 # P1
    after: 48h                             # 时长格式见第 00 章命名约定（Go 时长 + d 天）
    action: remind                         # remind | auto_approve | auto_reject | escalate
  lockRecord: true                         # 审批期间记录不可修改（违反时返回 record_locked）
```

| `assignees` 项 | 说明 |
|---|---|
| `user: <用户 ID>` | 指定人 |
| `role: <角色名>` | 应用角色的全部成员 |
| `managerOf: <CEL，结果为用户 ID>` | 指定人的直属上级 |
| `departmentLeaderOf: <CEL，结果为用户 ID>` | 指定人主部门的负责人 |
| `field: <字段名>` | 记录中 user / multiuser 字段的值 |
| `expr: <CEL，结果为用户 ID 列表>` | 表达式 |

- 审批人表达式求值出错（例如 `self.owner_id` 为 NULL）时该项解析为空。
- 解析出的审批人包含发起人时跳过发起人；跳过后为空，或解析结果本身为空时：流程挂起并通知应用管理员（不自动通过）。
- `mode: single` 解析出多于一人时按 `any` 处理，并在审计中记录。
- 步骤 `when` 求值出错时视为 `true`（执行该步骤）。
- 步骤 `when` 与审批人表达式中的 `self` 是发起时的记录快照，按对象字段类型求值（与流转 `guard` 相同，第 5.15.1 节：`decimal` / `money` / `percent` 为 double，`date` / `datetime` 为时间）；实例保存快照的字段类型，后续步骤按同一类型求值。
- **能力审批**：名为 `capability_<能力 ID 去掉 "<app>." 后，点换成下划线>` 的 `Approval` 用于 `Confirm = approval` 的能力（第 10.6.4 节），此时 `spec.object` 可以省略，步骤中不能引用 `self`。`capability_` 前缀只能用于这一用途。

### 5.8.1 组织审批（ADR-072～075，第 18 章 M5 起支持）

```yaml
spec:
  object: expense_claim
  steps:
    - name: dept_manager
      title: 部门经理
      assignees: [{departmentLeaderOf: self.owner_id}]
      cc: [{role: finance}]                 # 抄送：只读知会，不参与审批
      ccOn: approved                        # enter（默认，进入本步时）| approved（实例通过时）| finished（实例结束时）
    - name: line_managers
      title: 逐级上级
      when: "self.payable > 20000.0"
      assignees:
        - managerChain: {of: self.owner_id, untilLevel: 7, maxLevels: 3}   # 运行时展开为逐级子步骤
    - name: cfo
      title: 财务审批
      join: all                             # all（默认）| any：并行分支全部 / 任一完成后进入下一步
      parallel:                             # 与 assignees 二选一；2–10 个分支
        - {name: cfo, title: 财务总监, assignees: [{role: cfo}], mode: any}
        - {name: finance, title: 财务会签, when: "self.payable > 50000.0", assignees: [{role: finance}], mode: any}
      editableFields: [paid_on]             # 本步审批人同意时可填写的字段
      approverRequired: [paid_on]           # 其中必填的字段（⊆ editableFields）
  onReject: {to: any_previous, resubmit: to_returner}   # 也可写原来的字符串
  dedupe: adjacent                          # none（默认）| adjacent | all
  selfApprove: exclude                      # exclude（默认）| skip | keep
  allowDelegate: true                       # 默认 true
```

| 组织审批人 | 说明 |
|---|---|
| `managerChain: {of?, from?, untilLevel?, maxLevels?}` | `of`（CEL，用户 ID，默认发起人）的第 `from`（默认 1）级上级起沿 `users.manager_id` 逐级向上，到职级（`users.level`，ADR-070）≥ `untilLevel` 的人为止（含），最多 `maxLevels`（默认 10）级；跳过停用用户 |
| `leaderChain: {department?, untilLevel?, maxLevels?, includeSupervisor?}` | `department`（CEL，部门 ID，默认发起人主部门）起逐级取上级部门的负责人，截止同上；`includeSupervisor` 时最后加上起始部门的分管领导 |
| `departmentLeader: {department?}` | 部门的负责人 |
| `position: {code, department?, includeChildren?}` | 担任该岗位的人（可限定部门及其下级） |
| `roleInDepartment: {role, department?}` | 按部门授予的角色（ADR-071）中，授权范围覆盖该部门的成员；取离该部门最近一层的授权 |

- `untilLevel` 为整数或结果为 int 的 CEL（如 `"self.payable > 20000.0 ? 7 : 5"`）；都省略时只按 `maxLevels` 截止。
- 链式审批人（`managerChain`、`leaderChain`）只能单独作为一步的审批人，实例进入该步时一次性展开为串行子步骤 `<步骤名>#1..n`（每级一人，`single`），之后汇报线变化不影响已展开的子步骤；展开为空时按 11.5.2 第 9 条挂起。在分支与抄送中，链式审批人展平为一组人。
- 并行分支各自按 `mode` 判定；分支 `when` 为假时跳过该分支；任一分支拒绝即本步拒绝；`join: any` 时一个分支完成即取消其余分支的待办。
- `dedupe`：本步审批人已在上一步（`adjacent`）或任意之前步骤（`all`）同意时自动跳过该人；去掉后为空则跳过该步。`selfApprove`：`exclude` 去掉发起人（为空挂起，原有行为）；`skip` 只剩发起人时跳过该步；`keep` 发起人也审批。
- `editableFields` 只能是对象的可写字段（不能是只读、公式、汇总、自动编号、状态机字段）；能力审批不能设置。审批人同意时提交的字段值在同一事务中写入记录（11.5.2 第 3 条）。
- `onReject` 对象写法：`to: any_previous`（审批人可在拒绝之外把审批退回任一已完成步骤）| `initiator` | `previous` | `<步骤名>`；`resubmit: from_start`（默认，重新提交后从头审批）| `to_returner`（直接回到退回时所在的步骤）。

## 5.9 `Action` 与 `Script`

### 5.9.1 `Action`

```yaml
apiVersion: zeokeel.com/v1
kind: Action
metadata:
  name: calc_best_price
  id: act_01JF...
  title: 计算最优报价
  description: 根据客户等级和历史成交计算建议折扣
spec:
  object: opportunity           # 省略表示应用级动作
  kind: query                   # query（只读）| mutation
  input:                        # JSON Schema
    type: object
    properties:
      includeHistory: {type: boolean, title: 是否参考历史成交}
  output:
    type: object
    properties:
      suggestedDiscount: {type: number, title: 建议折扣}
  risk: low                     # low | medium | high | critical
  confirm: none                 # none | human | approval
  destructive: false
  run:
    script: pricing             # 或 workflow: calc_best_price_flow
```

| 键 | 必须 | 说明 |
|---|---|---|
| `object` | 否 | 对象名。给出时为对象级动作，能力 ID `<app>.<object>.<动作名>`；省略时为应用级动作，能力 ID `<app>.<动作名>` |
| `kind` | 是 | `query` / `mutation`，即能力的 `Kind`（第 10.4 节） |
| `input` | 否 | 参数的 JSON Schema（关键字限制同 5.5.2）。对象级动作的能力输入为 `{id, ...input 的属性}`；`mutation` 另带可选的 `idempotency_key` |
| `output` | 否 | 结果的 JSON Schema。给出时，脚本或流程的返回值必须符合它，否则调用返回 `internal` 错误并记录日志 |
| `risk` | 否 | 默认 `low`（第 10.1.2 节）；`critical` 时确认强制重新认证 |
| `confirm` | 否 | 默认 `none`。`approval` 时使用名为 `capability_<…>` 的 `Approval`（5.8、第 10.6.4 节） |
| `destructive` | 否 | 默认 `true`；作为 MCP 注解 `destructiveHint` 输出（第 10.1.3 节）。注解只是提示，不影响确认策略 |
| `mcp.tier` | 否 | 仅应用级动作：`core` / `extended`（默认）/ `hidden`（第 10.4.2 节）。对象级动作使用对象的 `mcp.tier`，此处写出即校验失败 |
| `run.workflow` / `run.script` | 二选一 | 执行体：`Workflow` 名或 `Script` 名 |
| `ui.confirmText` | 否 | 在站点上点击按钮后、执行前显示的确认文案（≤ 200 字）。给出时总是先确认；未给出时 `risk` 为 `high` / `critical` 的动作显示通用确认 "确定要执行「<显示名>」吗？"（ADR-050） |
| `ui.bulk` | 否 | 仅对象级动作，默认 `false`：`true` 时列表中选中多条记录可一次执行（逐条调用，汇总成功与失败条数）；`false` 时列表中只在恰好选中一条时可执行 |

**站点上的动作按钮（ADR-050）：** `<app>.ui.manifest` 下发当前用户有权执行的动作（第 12.3.1 节）。对象级动作在该对象的详情页右上角（流转按钮之前）与列表的选中行工具栏（第 12.3.6 节）中显示为按钮；`View(table)` 的 `actions` 给出时，该视图只显示其中列出的动作。有 `input` 时点击先弹出参数表单（按 `input` 渲染，必填与客户端校验同表单）；需要确认时（见 `ui.confirmText`）再确认；`confirm: human` / `approval` 照常走第 10.6 节的确认与审批。执行成功后提示 "已完成：<显示名>"，`output` 有属性时在结果对话框中按 `output` 的字段显示名列出结果；失败按第 12.10.6 节（ADR-041）显示。应用级动作随 manifest 下发（`object` 为空），站点暂不提供入口。

**命名：** 对象级动作名不得使用生成动词，不得与同一对象的流转名重复；应用级动作名不得使用领域保留名（`file` `approval` `job` `catalog` 等）。两类保留名都以第 00 章 "保留名" 表为准。

**授权：** 对象级动作按 `Role.permissions[].actions` 中的动作名授权（行范围与 `when` 按第 8.8 节写规则判定，`kind: query` 的动作同样适用）；应用级动作按 `Role.spec.appActions` 授权（5.6）。

**执行：**

- 动作本身不直接读写数据库；执行体只能通过能力访问数据（脚本的 `ctx.call`、流程的 `call: zeokeel`）。内部调用以调用者的 Principal、`ChannelWorkflow` 身份执行，同样经过权限检查；需要人工确认的内部调用返回 `confirmation_unavailable`（动作自身的确认在外层调用时已经完成）。
- `kind: query` 的动作只能调用 `Kind = query` 的能力，否则内部调用返回 `forbidden`。
- 动作**不是原子的**：每个内部 mutation 是独立事务。内部 mutation 自动带幂等键 `hex(sha256(<外层调用 ID> ":" <内部调用序号>))`；外层带 `idempotency_key` 重放时，已完成的内部调用不会重复执行。
  - **外层调用 ID**：请求带 `idempotency_key` 时为 `hex(sha256(principal_id ":" client_id ":" capability_id ":" idempotency_key))`，否则为请求 ID（随机，不保证重放安全）（第 10.7 节）。
  - **动作自身的幂等行**：动作没有贯穿始终的事务。`mutation` 动作的 handler 先以独立短事务按第 10.7 节占位（`status = 'pending'` 提交）；全部内部调用结束后，再以另一短事务把该行置为 `done` 并写入 `result`。重放时遇到 `done` 直接返回保存的结果；遇到 `pending`（上次执行中断，或并发执行中）时重新执行执行体，已完成的内部调用由内部幂等键去重。
- `run.workflow`：在调用请求内同步执行（5.7.1），流程输入 `input` 为动作的参数（对象级动作另含 `id`），流程输出为动作结果；超时 10 秒返回 `unavailable`。
- `run.script`：见 5.9.2。

### 5.9.2 `Script`

```yaml
apiVersion: zeokeel.com/v1
kind: Script
metadata:
  name: pricing
  id: scr_01JF...
  title: 报价算法
spec:
  language: javascript          # 唯一支持的语言
  timeoutMs: 1000               # 默认 1000，上限 10000
  source: |
    async function main(ctx, input) {
      const opp = await ctx.call("crm.opportunity.get", { id: ctx.record.id });
      var discount = opp.stage === "negotiating" ? 0.15 : 0.1;
      return { suggestedDiscount: discount };
    }
```

| 键 | 必须 | 说明 |
|---|---|---|
| `language` | 是 | 只允许 `javascript`：goja 实现的 ECMAScript 5.1 + 大部分 ES6+，支持 `async` / `await`；**不支持 ES 模块**（`import` / `export` 是语法错误） |
| `source` | 是 | 源码，≤ 64 KB。必须在顶层定义函数 `main(ctx, input)`（可以是 `async function`）；平台调用 `main`，返回值（或 Promise 的结果）即为执行结果 |
| `timeoutMs` | 否 | 默认 1000，上限 10000；超时由 `vm.Interrupt` 中断，调用返回 `unavailable` |

**运行时约束**（实现见第 11.8 节）：

- 每次执行使用新的 goja 运行时，在独立的 goroutine 中执行；调用栈深度上限 256（`SetMaxCallStackSize`）。
- 输入、输出均为 JSON，各 ≤ 1 MB；返回值必须能 JSON 序列化。
- 每次执行 `ctx.call` ≤ 100 次、`ctx.log` ≤ 100 条；不限制内存（限制只有超时、调用栈深度、源码与输入输出大小、调用与日志次数）。
- 全局环境只有 ECMAScript 内置对象与 `ctx`：没有 `require`、模块、定时器、网络、文件系统、环境变量。
- `ctx` 的内容：

| 成员 | 说明 |
|---|---|
| `ctx.call(capabilityId, args)` | 调用能力，返回 Promise，结果为能力的结构化输出；失败时 reject，错误对象带 `code`（第 10.5.1 节错误码）与 `message` |
| `ctx.record` | 对象级动作：`{id}`；应用级动作中不存在 |
| `ctx.user` | `{id, roles, departments, primaryDepartment, company, companies}`，同 CEL 的 `user`（company 没有时不出现，ADR-095） |
| `ctx.now` | 调用开始时间，RFC 3339 字符串 |
| `ctx.log(message)` | 写入调用日志（每次执行最多 100 条，每条 ≤ 1 KB） |

脚本只能通过 `ctx.call` 访问数据，调用同样经过权限检查。

## 5.10 `Form`（JSON Forms UI Schema）

```yaml
apiVersion: zeokeel.com/v1
kind: Form
metadata:
  name: opportunity_default
  id: frm_01JF...
  title: 商机表单
spec:
  object: opportunity
  purpose: [create, edit]       # create | edit | view
  uischema:                     # JSON Forms UI Schema
    type: VerticalLayout
    elements:
      - type: Group
        label: 基本信息
        elements:
          - {type: Control, scope: "#/properties/name"}
          - {type: Control, scope: "#/properties/customer"}
          - {type: Control, scope: "#/properties/amount"}
      - type: Group
        label: 折扣
        rule:
          effect: DISABLE
          condition:
            type: x-zeokeel-cel
            expression: "has(self.stage) && self.stage in ['won', 'lost']"
        elements:
          - {type: Control, scope: "#/properties/discount"}
          - type: Control
            scope: "#/properties/reason"
            rule:
              effect: SHOW
              condition:
                scope: "#/properties/discount"
                schema: {type: number, exclusiveMinimum: 0.3}
                failWhenUndefined: true
```

- 支持的 JSON Forms 元素：`VerticalLayout`、`HorizontalLayout`、`Group`、`Categorization` + `Category`、`Control`、`Label`。
- 规则效果：`SHOW`、`HIDE`、`ENABLE`、`DISABLE`、`READONLY`、`WRITABLE`。条件使用 JSON Forms 标准的 Schema 条件，以及 `AND` / `OR` 组合。字段可能为空时，Schema 条件应当设置 `failWhenUndefined: true`（否则字段为空时条件成立）。
- 平台扩展条件：`condition: {type: x-zeokeel-cel, expression: "<CEL>"}`，用于 JSON Schema 条件无法表达的情况（例如依赖当前用户角色）。
  - 前端加载 UI Schema 时**必须**把它预处理为 JSON Forms 3.6+ 的 `ValidateFunctionCondition`：`{scope: "#", validate: (ctx) => <用 packages/cel 求值>}`，变量 `self` = `ctx.fullData`（去掉值为 `null` 的键）、`user`（5.15.1）。
  - **禁止**把未转换的自定义条件交给 `@jsonforms/core`：core 对未知条件类型恒返回 `true`（例如 `HIDE` 规则会恒隐藏）。
  - 求值出错时视为 `false`，并在浏览器控制台告警。表单条件只影响显示，不是权限控制。
**`branding` 的 JSON Schema 片段**（`Application` 的 JSON Schema 由 Go 类型生成，第 5.16 节第 2 步；此处为规范性摘录）：

```json
{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "title":        {"type": "string", "minLength": 1, "maxLength": 40},
    "logo":         {"type": "string", "maxLength": 70000,
                     "pattern": "^data:image/(png|webp|svg\\+xml);base64,[A-Za-z0-9+/]+={0,2}$"},
    "primaryColor": {"type": "string", "pattern": "^#[0-9A-Fa-f]{6}$"},
    "navLayout":    {"enum": ["sidebar", "top"], "default": "sidebar"},
    "home":         {"type": "string", "pattern": "^(auto|todo|[a-z][a-z0-9]*(_[a-z0-9]+)*)$", "default": "auto"},
    "density":      {"enum": ["comfortable", "compact"], "default": "comfortable"},
    "footer":       {"type": "string", "maxLength": 200}
  }
}
```

- `branding` 的修改属于普通 DSL 发布（迁移计划没有步骤）；测试版站点显示草稿中的 `branding`，正式版站点显示已发布版本的 `branding`。`<app>.ui.manifest` 的输出携带它（第 12.3.1 节）。

- 没有为某个对象定义 `Form` 时，平台按字段顺序自动生成：每个非只读字段一个 `Control`，放在一个 `VerticalLayout` 中。
- 字段权限在渲染时自动生效：不可读的字段不渲染，只读字段渲染为禁用状态。`Form` 中不需要重复写权限。

## 5.11 `View`

```yaml
apiVersion: zeokeel.com/v1
kind: View
metadata:
  name: opportunity_pipeline
  id: viw_01JF...
  title: 商机看板
spec:
  object: opportunity
  type: kanban                  # table | kanban | calendar | dashboard | detail | pivot | gantt | tree
  kanban:
    groupBy: stage              # 必须是 enum 字段；拖动卡片 = 执行对应流转
    card: [name, total, owner_id]
  filter:                       # 视图默认过滤，结构同 query 能力的 filter（第 7 章）
    and:
      - {field: stage, op: nin, value: [won, lost]}
  sort:
    - {field: updated_at, dir: desc}
  actions: [win, lose]          # 视图上显示的流转和动作按钮
```

- `actions`：对 `table` 视图，列出时列表的选中行工具栏只显示其中的对象级动作（按列出的顺序），省略时显示当前用户可用的全部对象级动作；动作对选中的记录执行（第 5.9.1 节 `ui.bulk`）。`detail` 视图同理限定详情页的动作按钮。流转按钮的显示由状态机决定（详情页、看板拖动），不受此键影响。

| `type` | 专属配置键 | 说明 |
|---|---|---|
| `table` | `columns`（字段列表，可带 `width`）、`pageSize`（默认 50，上限 200）、`quickFilters` | 列表 |
| `kanban` | `groupBy`、`card` | 看板。拖动只在存在对应流转时允许 |
| `calendar` | `startField`、`endField`、`titleField` | 日历 |
| `dashboard` | `widgets[]`：`{type: metric \| bar \| line \| pie \| table \| pivot, title, object?, aggregate?: <同 aggregate 能力参数>, pivot?, sources?, join?, computed?}` | 仪表盘 |
| `detail` | `sections[]`：`{type: fields \| related \| history \| files \| approvals \| comments, ...}` | 详情页 |
| `pivot` | `rows`（1–2 个分组）、`columns`（≤ 1 个分组）、`metrics`（1–4 个，同 aggregate 指标）、`totals: {rows, columns}`、`maxColumns`（默认 20，上限 50） | 透视表（ADR-088） |
| `gantt` | `startField`、`endField`（必填，date / datetime）、`titleField`、`progressField`（percent / 数值）、`dependsOnField`（指向本对象的 multiref / ref）、`parentField`、`groupBy`、`scale: day \| week \| month` | 甘特图（ADR-088） |
| `tree` | `parentField`（必填，指向本对象的 ref）、`titleField`、`columns`（≤ 8）、`expandDepth`（0–3，默认 1）、`orderBy` | 树形列表（ADR-088） |

- 专属配置键放在与 `type` 同名的键下（如 `kanban:`）；只能出现与 `type` 对应的那一个。
- `dashboard`：每个 widget 调用一次 `<obj>.aggregate`（第 7.4 节），参数为 widget 的 `aggregate`；视图的 `filter` 与 widget 的 `aggregate.filter` 用 `and` 合并。显示规则：`metric` 取第一行的第一个指标；`bar` / `line` 以第一个 `groupBy` 为类目，有第二个 `groupBy` 时以其取值为系列（只用第一个指标），否则每个指标一个系列；`pie` 以第一个 `groupBy` 为扇区、第一个指标为值；`table` 列为全部 `groupBy` 字段与指标。`bar` / `line` 的系列超过 8 个时，可加总的指标（`count`、`sum`）把其余合并为 "其他"，其他指标截断；`pie` 的扇区超过 8 个时保留最大的 7 个，其余合并为 "其他"。
- 仪表盘部件的扩展（ADR-088）：`object` 指定部件统计的对象（默认视图的 `object`，此时视图 `filter` 不合并到部件）；`type: pivot` 的部件用 `pivot` 键（结构同 `pivot` 视图），不用 `aggregate`；`sources` 为 1–4 个具名来源 `{<别名>: {object, aggregate}}`（与 `aggregate` 二选一，只用于 `table` / `bar` / `line`），各来源的 `groupBy` 必须相同，按 `join`（必须出现在各来源 `groupBy` 中）在前端对齐成一张表；`computed`（≤ 8 项，只与 `sources` 一起）为 `{as, title, expr, format: number | percent | money}`，`expr` 是 CEL，变量为各来源的指标别名（`double`，缺失按 0），结果为 `double`，第 6 步按 `self.<别名>` 类型检查。前端按同一表达式子集（四则运算、比较、`?:`、`&&` / `||`）求值，除以 0 得空值。
- 透视：分组字段为可分组类型或带 `trunc` 的 date / datetime，`rows` 与 `columns` 合计不超过 3 个；`sum` / `avg` 只用于数值字段，`min` / `max` 用于数值或日期；数据来自 `<obj>.aggregate`（单元格 `groupBy` = rows + columns；需要合计时再按 rows、按 columns、不分组各取一次，合计以完整数据为准）；列按取值排序，超过 `maxColumns` 时只显示前 `maxColumns` 列并提示未显示的列数；可导出为 CSV（前端生成，所见即所得）。`totals.rows` 显示每行合计列，`totals.columns` 显示合计行。
- 甘特：按 `<obj>.query` 读取有开始日期的记录（≤ 500 条，超过时提示缩小筛选）；`dependsOnField` 画依赖连线；对 `startField` / `endField` 有写权限（`<obj>.update` 与字段级写）时可拖动条形调整日期（按天取整，调用 `update` 带 `row_version`），否则只读。
- 树形：先读根节点（`parentField` 为空），展开时按需读子节点（`parentField = <id>`，每层 ≤ 200 条）；上级记录不可读时，其下级作为根显示。
- 移动端不提供 `pivot`、`gantt` 视图与 `pivot` 部件，显示 "请在电脑上查看" 与 "打开桌面版"；`tree` 在移动端为逐层进入的列表（12.6）。
- 视图引用的字段（含 `filter`、`sort`）运行时仍按当前用户的字段权限处理：不可读字段不显示，引用不可读字段的过滤与排序按第 8.8 节读规则第 4 条拒绝。
- 没有定义时，平台为每个对象自动生成 `table`（前 8 个字段）和 `detail`（全部字段 + 所有反向关系 + 历史 + 附件 + 审批记录）。

## 5.12 `Navigation`

```yaml
apiVersion: zeokeel.com/v1
kind: Navigation
metadata:
  name: main
  id: nav_01JF...
  title: 主菜单
spec:
  items:
    - title: 销售
      icon: trophy
      children:
        - {view: opportunity_pipeline}
        - {object: customer}           # 打开该对象的默认列表视图
        - {object: opportunity}
    - title: 我的待办
      builtin: my_tasks                # 内置页面：my_tasks | my_approvals | notifications
```

菜单项按当前用户权限过滤：无读权限的对象和视图不显示。

`icon`（任一菜单项可写）取自应用图标库（第 5.4 节），另可用 `table`、`folder`、`check-square`、`bell`、`bars`、`unordered-list`；未写时界面按类型给默认图标：分组 `folder`、对象 `profile`、视图按类型（`table` → `table`、`kanban` → `project`、`calendar` → `calendar`、`dashboard` → `dashboard`、`pivot` → `pie-chart`、`gantt` → `schedule`、`tree` → `apartment`）、内置页（`my_tasks` → `check-square`、`my_approvals` → `audit`、`notifications` → `bell`）；未知名称显示通用图标。侧边栏折叠时只显示图标，悬停显示名称（ADR-136）。

## 5.13 `Prompt`

```yaml
apiVersion: zeokeel.com/v1
kind: Prompt
metadata:
  name: weekly_report
  id: prm_01JF...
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

映射为 MCP `prompts/list` 和 `prompts/get`。

## 5.14 `Connector`（P1）

```yaml
apiVersion: zeokeel.com/v1
kind: Connector
metadata:
  name: erp
  id: con_01JF...
  title: ERP 系统
spec:
  baseUrl: https://erp.internal.example.com/api
  auth:
    type: bearer                 # none | basic | bearer | oauth2_client_credentials
    secretRef: erp_token         # 密钥存在 app_<key>_sys.secret（加密），DSL 中只写引用名
  allowedPaths: ["/orders/*", "/customers/*"]
  timeoutMs: 5000                # 实际超时 = min(timeoutMs, 30000)，省略时 10000
```

- 出站请求遵守第 16.6 节：`baseUrl` 必须是 `http://` 或 `https://`（内网地址允许，ADR-027）；响应上限 1 MB。
- `allowedPaths` 中 `*` 只匹配一个路径段；路径在匹配前按第 16.6 节 "路径限制" 规范化，实际请求使用规范化后的路径。

## 5.15 CEL 环境

### 5.15.1 变量

| 变量 | 类型 | 可用位置 |
|---|---|---|
| `self` | 当前记录（map） | 校验、公式、守卫、审批条件、行级条件、动作条件、表单条件 |
| `oldSelf` | 更新前的记录（map）；`optionalOldSelf: true` 时为 optional | 校验中的状态转换规则（5.5.5） |
| `user` | `{id, roles: list(string), departments: list(string), primaryDepartment, level: int, company, companies: list(string)}`；`level` 为职级（主岗位职级，没有岗位时为 0，ADR-070；不可翻译为 SQL）；`company` 为主公司（主部门所属公司，没有时不存在），`companies` 为各部门所属公司（ADR-095；二者不可翻译为 SQL） | 所有位置（流程中为 `run-as` 身份对应的用户） |
| `now` | timestamp | 所有位置 |
| `input` | 流转或动作的输入；流程中为实例输入（规范的 `$input`） | 守卫、审批条件、动作条件、流程 |
| `child` | 子记录 | rollup 的 `filter` |
| `ref` | `ref.<本对象 ref 字段>.<目标字段>`：关联记录（只读一层；未设置或目标已删除时该字段不存在）（M5 起，ADR-062） | 服务端：校验、约束、守卫、审批条件、`Role.when`、Posting / Conversion；不能用于公式、行级条件、汇总过滤、表单条件 |
| `parent` | 组成明细的父记录 | 同 `ref`，只在组成明细对象上 |
| `children` | `children.<组成关系名>`：明细列表（列表长度上界取 `maxItems`） | 同 `ref`，只在有组成关系的对象上 |
| `line` | 当前明细行 | Posting 的 `where` / `key` / `increment` / `set`（有 `for` 时）；Conversion 的 `lines.*` |
| `event` | CloudEvents 信封（平台扩展） | 流程（事件触发时） |
| `request` | 入站请求 `{method, headers（名称小写）, query, remoteIp, body \| email}`；公开表单中为 `{remoteIp, values, email?}`（均为 `dyn`） | `Inbound` 的 `when` / `dedupe` / `call.args` / `response.body`，`PublicForm` 的 `defaults`（5.20、5.21） |
| `result` | 被调用能力的输出（`dyn`） | `Inbound` 的 `response.body` |
| `context` `output` `workflow` `task` `runtime` | 对应 Open Workflow 的 `$context` `$output` `$workflow` `$task` `$runtime` | 流程 |

**NULL 与求值错误：**

- 绑定到 CEL 的记录（`self`、`oldSelf`、`child`、`event.data.record`）中，值为 NULL 的字段**不出现**：`has(self.x)` 为 `false`，直接访问 `self.x` 是求值错误。判断是否有值必须用 `has()`；`self.x == null` 不能用来判断空值。
- 求值出错时的处理：

| 位置 | 出错时 |
|---|---|
| 校验规则 | 访问值为空的字段（`self` / `oldSelf` 中不出现的记录字段）导致的求值错误：跳过该规则；其他求值错误：视为失败，返回 `message`（5.5.5） |
| 公式 | 字段写 NULL 并返回警告（第 7.6 节） |
| 流转 `guard` | 视为 `false`，拒绝并返回 `guardMessage` |
| `Role` 的 `when` | 视为 `false`（不授予） |
| 流转的 `approval.when` | 视为 `true`（需要审批） |
| `Approval` 步骤的 `when` | 视为 `true`（执行该步骤） |
| 审批人表达式 | 该项解析为空（5.8） |
| 表单条件 | 视为 `false`（5.10） |
| 流程表达式 | 当前任务 faulted（可被 `try` 捕获） |

### 5.15.2 函数库

除 CEL 标准库（字符串、列表、时间戳、`has`、宏 `all` / `exists` / `exists_one` / `map` / `filter`）与 optional 类型（cel-go `cel.OptionalTypes()`）外，平台注册：

| 函数 | 说明 |
|---|---|
| `today()` | 应用时区的今天（timestamp，00:00） |
| `daysBetween(a, b)` | 两个 timestamp 相差的整天数 |
| `addDays(t, n)` | timestamp 加 n 天（应用时区） |
| `round(x, n)` | 银行家舍入（half-even），保留 n 位小数 |
| `user.hasRole(name)` | 当前用户在本应用中是否拥有该角色 |
| `isSubordinateOf(userId, managerId)` | 汇报关系（含间接下属） |
| `inDepartment(userId, deptId)` | 用户属于该部门或其下级部门 |
| `deptUnder(deptId, ancestorId)` | 部门是 `ancestorId` 本身或其下级部门（ADR-077） |
| `distinct(list)` | 去重，保留首次出现的顺序（不可翻译为 SQL） |
| `isWorkday(t[, cal])` | M5（ADR-090）：`t` 所在日期（按日历时区）是否工作日 |
| `workdaysBetween(a, b[, cal])` | `[a, b)` 中的工作日数（按日历时区的日期；`b` 早于 `a` 时为负） |
| `addWorkdays(t, n[, cal])` | 加 `n` 个工作日（可为负），保持当地钟点；`|n| > 3660` 时求值出错 |
| `addWorkHours(t, d[, cal])` | 加工作时长 `d`（duration，可为负）：只在工作时段内前进；`t` 不在工作时段时从下一段开始计 |
| `workHoursBetween(a, b[, cal])` | `[a, b)` 中的工作时长（duration；`b` 早于 `a` 时为负） |

- 标准库中的 `matches(s, re)` 使用 RE2 语法。
- 哪些函数和结构可以翻译为 SQL（行级条件、汇总过滤、有损类型转换），**以第 8.6 节为唯一依据**；本节不重复列出。

**函数语义补充**（Go 与前端 cel-js 实现必须一致，由第 17.1 节的一致性用例覆盖）：

- **`today()`**：应用时区当天 00:00 的 timestamp。例如应用时区为 `Asia/Shanghai`、当前时刻为 `2026-12-09T17:30:00Z` 时，`today()` 为 `2026-12-09T16:00:00Z`（上海 12 月 10 日 00:00）。
- **`daysBetween(a, b)`**：**日历日**之差 `b − a`（可为负）。先把 `a`、`b` 分别换算为应用时区中的日期，再求日期之差；不是 `(b − a) / 24h` 取整。因此同一天的 00:00 与 23:59 相差 0 天，前一天 23:59 与后一天 00:01 相差 1 天；夏令时切换日（23 或 25 小时）也按 1 天计。
- **`addDays(t, n)`**：在应用时区中加 `n` 个**日历日**，保持当地钟点（夏令时切换前后 UTC 偏移不同，例如 `America/New_York` 中 `2026-03-07T12:00-05:00` 加 2 天为 `2026-03-09T12:00-04:00`）。`|n| > 1000000` 时求值出错。
- **`round(x, n)`**：银行家舍入（half-even），以 `x` 的**最短十进制表示**为准做精确十进制舍入（例如 `2.675` 按 `"2.675"` 而不是其二进制近似值 `2.67499…` 处理），因此 `round(2.675, 2) == 2.68`、`round(2.665, 2) == 2.66`、`round(1.005, 2) == 1.0`。这与 SQL 端 `round_half_even(numeric, int)` 对同一十进制值的结果一致。`n` 可以为负（`round(1250.0, -2) == 1200.0`）；`|n| > 308` 或 `x` 为 NaN / ±Inf 时求值出错；结果 `-0` 归一为 `0`。`x` 必须是 double（int 先用 `double()` 转换）。在可翻译为 SQL 的位置，`n` 必须是整数常量（第 8.6 节）。
- **`user.hasRole(name)`**：区分大小写；只有成员形式，没有全局函数 `hasRole(name)`。
- **`isSubordinateOf(userId, managerId)`**：`userId` 是 `managerId` 的直接或间接下属；**不含本人**。**`inDepartment(userId, deptId)`**：`userId` 的任一所属部门是 `deptId` 或其下级部门；**不含上级部门**。两者对不存在的 ID 返回 `false`。**`deptUnder(deptId, ancestorId)`**：`deptId` 等于 `ancestorId` 或是其下级部门；不在部门树中的 ID 返回 `false`（即使两参数相同）。内存求值时由平台注入的组织关系接口查询（`internal/expr` 的 `Org`；`deptUnder` 需要其同时实现 `DeptOrg`，否则求值出错；前端 `OrgResolver.deptUnder`），SQL 形式见第 8.6 节。
- **工作日函数**（M5，ADR-090）：`cal` 为平台工作日历名（第 4.5.9 节），省略时取 `Application.spec.calendar`，再省略为 `default`。工作日 = 日历 `weekdays` 中的日子，去掉 `holiday` 特殊日期，加上 `workday`（调休上班）特殊日期；调休上班日的时段为特殊日期的 `hours`，没有时为日历的 `hours`。日期按日历的时区换算。查找范围超过 ±10 年、日历不存在时求值出错（按 5.15.1 的位置规则处理）。这些函数**只在服务端求值**：不可翻译为 SQL（行级条件、汇总过滤中使用时校验失败，第 8.6 节），前端不实现（属于 serverOnly 函数，含它们的表单规则与条件以服务端结果为准，ADR-067）。公式中使用时，结果是**写入时**的快照：修改日历不会回算已有记录；需要随日历变化的值用服务时限（5.5.13）或流程。示例：请假工作日天数 `workdaysBetween(self.start_date, addDays(self.end_date, 1))`。
- **字符串比较**：`<` `<=` `>` `>=` 按 **Unicode 码点**比较（CEL 规范），与排序规则无关；`'B' < 'a'`、`'甲' < '乙'` 为 `false`（`甲` U+7532 > `乙` U+4E59）。增补平面字符按码点而不是 UTF-16 码元比较（`'😀' > 'ﬁ'`）。`size(s)` 为码点数。SQL 中的对应形式见第 8.6 节（`COLLATE "C"`）。
- **整数与除以零**：int 运算溢出（含 `-(-9223372036854775808)`、`-9223372036854775808 / -1`）、int 除以零或对零取模是求值错误；double 除以零按 IEEE 754 得到 ±Inf / NaN（CEL 标准），不是错误。SQL 中两者都表示为 NULL（第 8.6 节）。
- **未启用的扩展库**：只启用 CEL 标准库与 optional 类型。cel-go 的 `ext.Strings`（`upperAscii`、`lowerAscii`、`split`、`substring`、`trim`、`indexOf`、`replace`、`join`、`format` 等）、`ext.Math`、`ext.Lists`、`ext.Encoders` 等扩展**均未启用**，使用时编译失败；前端执行器必须同样拒绝（cel-js 内置了其中部分字符串函数，需要在检查阶段拒绝）。

### 5.15.3 限制

- 每个表达式的源码长度不超过 2048 字符。
- 编译时估算成本（cel-go `Env.EstimateCost`），估算的最大成本超过 10000 的表达式拒绝保存。平台实现 `checker.CostEstimator`，以字段的 `maxLength` / `maxItems` 作为字符串、列表的尺寸上界；未声明上界的字符串按 4096、列表按 1000 计算。因此对字段使用 `matches`、`size`、宏时，应当在 Schema 中声明 `maxLength` / `maxItems`。
- 运行时成本上限 100000（cel-go `cel.CostLimit`），超过则求值失败（按 5.15.1 的出错规则处理）。
- 成本估算的尺寸上界按字段路径取：`self.x`、`oldSelf.x`、`child.x`，以及 `optionalOldSelf: true` 时经过 optional 取值的 `oldSelf.value()`、`oldSelf.value().x`、`oldSelf.orValue(…)`、`oldSelf.?x`。列表元素（字符串）没有单独的上界，按 4096 计算，因此对列表做嵌套宏并比较元素（如 `self.tags.all(x, self.tags.exists(y, y == x))`）即使声明了 `maxItems` 也可能超限。结构未知的 `dyn` 值（`input`、流程变量、表单条件的 `self`）中，作为宏迭代范围的列表按 1000 个元素、其余（字符串等）按 4096 字节估算，与上面未声明上界时的取值相同（例如 `input.items.all(i, i.qty > 0)` 可以通过）；嵌套宏仍会超限。
- 跨对象变量：`ref.<f>.<g>` 的尺寸上界取目标字段；`children.<rel>` 的列表上界取组成关系的 `maxItems`。
- 前端使用 `@marcbachmann/cel-js` 求值表单条件和规则；含 `ref` / `parent` / `children` 的规则前端跳过，以服务端结果为准。cel-js 没有成本机制，前端不做成本限制，后端结果为准。CI 中有一组一致性测试用例，Go 和 JS 两端必须得出相同结果（第 17 章）。

## 5.16 校验流程

保存草稿和发布前，平台按以下顺序校验，任何一步失败都返回全部错误（带资源、路径、行号）。规模要求（ADR-504）：约 5 MB 的应用解析加第 1–6 步不超过 3 秒；文档数不少于 64 时并行解析、按原顺序编号；校验器内按名查找资源为常数时间，不得随资源数平方增长。各步如下：

1. YAML/JSON 语法。换行只接受 LF 或 CRLF，单独的回车符（CR）报语法错误（行列定位按 LF 计算，ADR-494）。`apiVersion` 的组名在此之前已按第 5.2.4 节改写为 `zeokeel.com`（保存草稿时）；之后各步只接受 `zeokeel.com`。
2. 每个资源的结构：用平台为每个 `kind` 发布的 JSON Schema（可通过 `zeokeel dsl schema` 导出，也是编辑器补全的来源）校验。已废弃的键（`Application.spec.mcp.enabled`、`Object.spec.mcp.hidden`）在此报错。
3. 内嵌标准的校验：JSON Schema 元模式校验（并检查 5.5.2 的允许 / 禁止关键字，以及字段约束能否被满足：`minLength` ≤ `maxLength`、`minItems` ≤ `maxItems`、`uniqueItems` 枚举数组的 `minItems` 不超过枚举个数、`minimum` / `maximum` / `exclusive*` 之间留有值、`multipleOf` > 0 且区间内有倍数；长度上限 10485760、元素个数上限 10000，ADR-508）；Open Workflow 文档用官方 Go SDK v4.1.0 解析校验（SDK 按 jq 校验运行时表达式，校验前把每个 `${ … }` 替换为 jq 合法的占位符，CEL 在第 6 步检查；SDK 的错误定位到最内层出错的任务或字段），并检查 5.7.1 的子集（含 `call` 只能是 `zeokeel`（或规范形式 `zeokeel:1.0.0@default`）、`http`、`mcp`；`then` 只能是 `continue` / `exit` / `end` 或同一任务列表中的任务名；`schedule.on` 与 `listen.to` 必须给出 `one` 或非空的 `any`；`schedule` 只支持 `on` 与 `cron`、cron 恰好 5 个字段、单个流程文档的任务数含嵌套不超过 200（第 11.4.3 节））与 5.7 的约定；JSON Forms UI Schema 结构校验；`Script` 源码用 goja 编译（语法错误、使用 `import` / `export`、缺少顶层 `main` 均报错）。
4. 命名：api_name 规则（第 00 章）；**保留名**（第 00 章 "保留名" 表：应用 key、对象名与应用级 `Action` 名、流转名与对象级 `Action` 名）；角色名 `admin`、`Approval` 名前缀 `capability_`（5.6、5.8）；物理名重用（第 6.5 节）；BI 中间表视图名 `<对象 api_name>__<字段 api_name>` ≤ 63 字节（第 6.18 节）；MCP 工具名长度和冲突（第 10.2 节）；inputSchema 序列化后 ≤ 8 KB（第 10.4.3 节）；`core` 层工具数 > 30 时警告（第 10.9.1 节）。
5. 引用：ref 指向的对象存在（跨应用时目标应用与对象存在）；视图、表单、导航引用的字段和对象存在；流转引用的 `Approval` 存在且属于本对象；字段列表（索引、`requiredFields`、检索字段等）中没有重复项；`transitions[].roles`、`appActions`、`assignees.role` 引用的角色存在；`Action.run` 引用的 `Workflow` / `Script` 存在，被 `Action` 同步调用的流程不含 `wait` / `listen` / `call: http`；`call: zeokeel` 的任务给出字符串 `with.capability`；事件过滤写死的 `type` 是平台事件或本应用流程 `emit` 的类型、`subject` 是本应用存在的对象 / 审批 / 流程 / 入站接口、`data` 只含该类事件有的键，`record.transitioned` 的 `transition` / `from` / `to` 是该对象状态机的取值，`data.record` 中的字段存在且取值类型与枚举可能成立（否则流程永远不会触发，ADR-509）；视图过滤 `eq` / `ne` / `in` / `nin` 的字面量按字段类型与枚举检查（`$me` 等占位符除外）；仪表盘单对象部件的 `aggregate` 与多来源一样检查分组与指标字段，并按该对象 aggregate 能力的 inputSchema 检查；脚本 `ctx.call` 写死的能力 ID 存在、写死的参数符合能力的 inputSchema（变量与表达式留到运行时），错误定位到脚本中的行；流程调用的能力存在、`Expose.MCP = true`，且为 `Kind = query` 或 `Idempotent = true`；流程调用的参数符合目标能力的 inputSchema（ADR-505）：本应用能力的定义按草稿生成（与运行时注册同源），其他应用与平台能力按当前注册表快照；字面量按类型、范围、枚举、格式、未知参数与必填检查，整值为 `${ … }` 的参数及其子节点、整个 `args` 为表达式、能力 ID 为表达式时留到运行时；拿不到定义时（离线校验其他能力、含外部对象的应用）不检查；`run-as: system` 的流程写死的能力 ID 属于本应用或为 `platform.notification.send`；`webhooks[].events` 是 5.7.2 中的 type；自动编号格式（5.5.3）；`x-zeokeel-ref.match` 的字段与类型（5.5.3）；`Action.spec.ui.bulk` 只用于对象级动作（5.9.1）；带 `pattern` 的字段可得到能力示例（5.5.2 `examples` 一行）；组成关系、带值、Posting、Conversion 的引用与结构规则（5.5.11、5.5.3、5.18、5.19）；`pivot` / `gantt` / `tree` 视图与仪表盘部件的字段、来源与 `join`（5.11）；`PrintTemplate` 的对象、`expand`、`lines`、角色、CSS 与模板语法（5.22）；`Inbound` 的鉴权、密钥名、IP 白名单、`runAs` 与被调用能力（5.20）；`PublicForm` 的对象、字段白名单、`defaults`、身份字段、表单与进度字段（5.21）；表单 `Control` 的 scope 可以是组成关系名。`Application.spec.calendar` 与对象 `sla[].calendar` 引用的平台工作日历存在；对象 `sla` 的写回字段与通知字段、角色（5.5.13）。
6. CEL：编译、类型检查、成本估算（5.15.3）；行级条件与汇总过滤必须属于可翻译子集（第 8.6 节；`objects` 为多个对象或 `"*"` 的行级条件对每个目标对象分别检查）；字段按逻辑类型声明，字段级规则中 `self` 的成本上界取该字段的 `maxLength` / `maxItems`；`optionalOldSelf` 与 `when` 的组合（5.5.5）；`read` 动作上的 `when`（第 8.7 节）；仪表盘 `computed` 表达式（5.11）；约束、`editableWhen`、Posting、Conversion 的表达式按 5.15.1 声明 `ref` / `parent` / `children` / `line`，跨对象取值只能读一层；`Workflow`（`evaluate.language: cel`）中的每个 `${ … }`：变量为 5.7 第 2 条的流程变量与 `user`、`now`（均为 `dyn`；`event` 只在事件触发即有 `schedule.on` 的流程中存在，其他流程引用 `event` 时报错），任务的 `if`、`switch` 分支与 `catch` 的 `when` / `exceptWhen` 结果必须为 bool，其余位置为任意类型；事件触发流程中 `event.<属性>`、`event.data.<键>`、`event.data.record.<字段>` 按 `schedule.on` 订阅的事件类型与对象核对（多个过滤器取并集，有自定义事件或没写 type 时不核对 data，ADR-509）。对象 `sla` 的 `start` / `pause` / `stop` 结果为 bool、`target` 为 duration（变量 `self`、`user`、`now`）。
7. 依赖：公式依赖环、汇总依赖环、汇总层数（≤ 3）、状态机可达性（每个状态都能从 `initial` 到达，否则警告）。
8. 运行时编译（ADR-508）：前 7 步全部通过后，按服务端发布与加载快照的链路离线编译草稿——物理模型（含行级策略与汇总函数）、BI 视图、首次发布的建表计划、数据模型与生成能力、每个 `Workflow` 的流程编译、流程与审批定义、`Action` 能力、能力注册与能力集合；任何一步失败都报告为错误（代码 `runtime_compile`，定位到出错的资源，定位不到时落到 `Application`）。这一步保证 "过了检查就能发布、能加载"：前 7 步漏掉的问题在保存时报告，而不是发布或加载快照时才失败；含外部对象时跳过数据模型及之后依赖它的步骤（来源表结构要连库读取）。同一份草稿只编译一次（保存与随后的发布共用）。保存草稿、发布与 `zeokeel dsl validate` 都执行这一步；加载已发布版本的快照时不再执行。
9. 与当前版本的兼容性：生成迁移计划（第 6 章），给出风险等级。

检查器的完备性由三组测试保证（ADR-508，第 17 章）：**正向用例库**（`cmd/zeokeel/testdata/dslcorpus/valid`，覆盖全部资源类别）与全部官方模板都必须通过第 1–8 步并能按服务端链路发布、加载；**负向用例库**（`cmd/zeokeel/dsl_corpus_invalid_test.go`，按语法、结构、命名、类型、引用、逻辑矛盾、状态机、流程、脚本、权限分类）每个用例都必须被拒绝，且错误定位到出错的资源与位置；**语义变异测试**对模板与正向用例做删键、换名、换类型、复制列表项、交换、搬子树、改表达式等变异，检查器放行的变异必须能按服务端链路编译，并在 PostgreSQL 临时 schema 中预演首次发布成功——第 1–7 步自身（不含第 8 步）放行而运行时失败的变异都算检查器漏洞，要在前 7 步补上精确的规则与提示。

**一次报出全部错误（ADR-510）**：第 1、2 步出错的文档不放进应用，其他文档照常组装并继续执行第 3–7 步，因此一次保存就能拿到所有资源的问题，不必改一处、存一次；被排除资源上的后续诊断，以及消息中以完整标识符提到被排除资源名的诊断都不报告（避免 "对象不存在" 之类的连带错误）；只有 Application 资源本身缺失时才报 "缺少 Application 资源"。第 8 步仍只在前 7 步全部通过后执行。

**结构化诊断（ADR-510）**：每条诊断在原有字段（`severity`、`step`、`code`、`doc`、`kind`、`name`、`path`、`line`、`column`、`message`）之外，按需给出：`resourceId`（资源稳定 ID）、`resourceLine`（在该资源文档内的行号，只读单个资源时据此定位）、`actual`（出错位置当前值的 JSON，超过 200 字节时省略）；引用错误（字段、角色、对象不存在）另给 `rule`（`ref.field` / `ref.role` / `ref.object`）、`allowed`（可用候选，最多 50 个）、`suggestion`（大小写无关、编辑距离不超过名字长度三分之一的唯一最近候选）与 `fix`（JSON Patch 子集，`{op: replace, path, value}`，路径相对资源根，只在出错位置的值正是该名字时给出）。新字段都可省略，旧客户端照常使用。

**增量检查（大应用，ADR-512）**：输入 ≥ 256 KB 时，检查结论按资源缓存，改一个资源只重查受影响的部分，结果与全量检查逐条相同：
- 第 3、5、6 步中针对单个资源的检查（对象、角色、动作、脚本、表单、视图、打印模板、流程、审批的引用与表达式检查）按输入指纹缓存报出的诊断。指纹含资源原文、它按名字提到的资源（对象再展开一层：其提到的与提到它的资源）、提到它的资源、Application 原文与校验选项；检查中的外部查询（其他应用的对象、平台能力、工作日历、本应用能力的参数定义、某类资源的全部名字）逐条记下问题与答复，回放前重新询问，答复变了就重查。回放的诊断按本次的文档重新定位行号。名字与稳定 ID 唯一、依赖环、工具名冲突、计数类等全局检查每次对整个应用执行。
- 本应用能力的参数定义按对象生成（`Options.OwnObjectCapabilities`）：只编译该对象、组成明细、主对象与转换目标（`App.CapabilityClosure`、`App.Restrict`，按名字查找仍在完整应用中进行），按这些对象的指纹缓存。
- 第 8 步：每个对象生成能力 "逐个通过注册检查" 的结论与集合级摘要按同一指纹缓存，集合级检查（ID、工具名、`mcp.names` 与别名）每次对全部摘要执行；流程按定义缓存编译结果；物理模型（含 RLS 策略）、建表计划、BI 视图与流程审批定义每次对整个应用执行，与其余部分并行。按对象的部分生成失败或有能力不通过时整应用重新生成，错误文本与全量一致。
- 差分测试 `TestIncrementalMatchesFull` 在全部种子的随机语义修改上比较开缓存（增量、按对象生成）与关缓存（全量、整应用生成）的诊断，必须完全一致；`TestDraftObjectInputSchemasMatchFull`、`TestDraftObjectSpecsMatchFull` 比较按对象与整应用生成的能力定义。发布仍按发布时的输入完整校验。
- 分配稳定 ID（ADR-516）：大应用中解析缓存未命中的文档只解析 YAML、从语法树读出 kind、名称、字段名与流转 / 索引个数（含锚点、别名、标签、合并键或 kind / 名称不是普通字符串的文档仍完整解析）；改写后对结果完整解析一次（结果进解析缓存，保存流程随后直接用），有转换或解码问题时退回完整解析的路径。`TestAssignIDsLightMatchesFull` 与模糊目标 `FuzzAssignIDsLight` 比较两条路径，结果与诊断须逐字节一致。

## 5.17 DSL 编辑能力

能力清单以第 10.4.2 节为准：

| 能力 | 说明 |
|---|---|
| `<app>.dsl.get` | 获取当前发布版本或指定版本（`content` 与 `sources`） |
| `<app>.dsl.schema` | 获取各 kind 的 JSON Schema（第 5.2.4 节） |
| `<app>.dsl.versions` | 版本历史（版本号、发布人、时间、迁移 ID、业务语言的变更摘要 `summary`，ADR-043） |
| `<app>.dsl.draft.get` | 获取当前草稿 |
| `<app>.dsl.draft.save` | 保存草稿（整份或按资源）。导入 DSL 即整份保存草稿；接受任意组名，保存时改写为 `zeokeel.com`（第 5.2.4 节）。v2：按资源保存时可用 `remove`（资源稳定 ID 或 `<Kind>/<name>` 列表）删除草稿中的资源；可选 `ifContentHash`：与当前草稿（无草稿时为当前发布版本）的 `content_hash` 不一致时返回 `conflict`，不保存（AI 提议的逐项接受用它防止覆盖他人的修改，第 14.3 节）。保存后 `valid = true` 且应用有测试环境时，自动入队测试环境同步（第 6.20.2 节） |
| `<app>.dsl.draft.validate` | 执行 5.16 校验。v2：可选输入 `sources`（与 `draft.save` 相同的资源文本集合，表示**候选**：当前草稿（无草稿时为发布版本）叠加这些资源、去掉 `remove` 列出的资源）——只校验，不保存；此时另输出 `candidate`：基线与候选的 `contentHash` 及相对基线的资源级变更（`before` / `after` 完整文本、`afterHash`、`requires`，细节见第 19 章） |
| `<app>.dsl.draft.plan` | 返回与当前发布版本的资源级差异，以及迁移计划与风险等级；输入 `rehearse: true` 时另返回预演报告（第 6.6.5 节）。v2：可选输入 `sources` / `remove`，对候选而不是已保存的草稿生成差异与计划（不允许与 `rehearse` 同时使用） |
| `<app>.dsl.draft.revert`（v2） | 把草稿中的指定资源恢复为当前发布版本的内容（发布版本中不存在的资源从草稿中删除）。输入 `{resources: [<资源稳定 ID 或 Kind/name>], ifContentHash?}`，输出与 `draft.save` 相同。草稿因此与发布版本完全相同时，草稿置为 `discarded`。构建工作室 "变更" 面板的逐项撤销使用它（第 14.3.4 节） |
| `<app>.dsl.outline`（ADR-511） | 大纲：当前草稿（无草稿时为发布版本）每个资源一行 `{id, kind, name, title, startLine, endLine, bytes, hash, summary}`，`kind` 过滤，`offset` / `limit`（≤ 1000）分页。`hash` 为资源文本的 SHA-256，供 `patches[].ifHash` 使用 |
| `<app>.dsl.read`（ADR-511） | 读取一个资源（`<Kind>/<name>` 或稳定 ID）或其中一个 JSON Pointer 路径的原文，含资源内起止行号与 `hash`；超过 16 KB 时按行分页（`fromLine` / `nextLine`）。`deps: true` 时附带它引用的资源的签名（对象：字段名、类型、标题、必填、枚举、引用目标、计算 / 只读；关系；状态机），不用读完整依赖就能写对引用 |
| `<app>.dsl.search`（ADR-511） | 在全部资源中按文本或正则（`regexp`）搜索，`keys: true` 只匹配映射键；返回资源、行号与所在路径，`limit` ≤ 200 |
| `<app>.dsl.refs`（ADR-511） | 查找资源或对象字段（`Object/<对象>#<字段>`）的全部引用处：`sites` 为检查器能定位的引用（资源、JSON Pointer、行号），`mentions` 为文本中出现但检查器不依赖的位置（标题、说明等），供人工判断 |
| `<app>.dsl.publish` | 发布（触发迁移）。确认要求按迁移计划风险（第 6.15 节、第 10.1.2 节） |
| `<app>.dsl.rollback`（ADR-097） | 回滚到历史版本：把版本 `toVersion` 保存时的原文存为草稿（保留稳定 ID）并返回计划；之后新增的字段与对象发布时进入回收站。不发布（第 6.21 节） |

**按路径修改与改名（ADR-511）**：`draft.save`、`draft.validate` 与 `draft.plan` 的候选输入另接受：

- `patches: [{resource, ifHash?, ops: [{op, path, value?}]}]`（≤ 500 项，每项 ≤ 200 个操作）：按 JSON Pointer 修改基线中的资源（也可以是本次 `sources` 新增的资源），`op` 为 `set`（键不存在时新增，数组末段 `-` 为追加）、`add`（在数组下标前插入）、`remove`、`rename`（映射键改名为 `value`，位置不变）。只改写涉及的节点，其余文本、注释与键顺序保持不变；每个操作改写后重新解析，与按 JSON 计算的结果核对，不一致时依次重写父节点、祖先、整个资源。不能修改 `kind`、`metadata.name`、`metadata.id`（改名用 `renames`）。`ifHash` 与资源当前文本的哈希不一致时返回 `conflict`（`details: {resource, hash}`）。`patches` 在 `sources` / `remove` 之后按顺序应用。
- `renames: [{target, to}]`（≤ 20 项）：把资源或对象字段改名，并改写全部引用处。引用处由检查器确定：把目标改成一个不存在的名字后重新校验，新出现的错误就是引用处；按 "值中的标识符 → 映射键 → 两者 → 表达式的错误列 → 单个出现处" 依次尝试改写，直到这些错误消失（至多 8 轮）。随名字派生的名称（流程的 `document.name`、能力审批名 `capability_<对象>_<动作>`）一并改写。稳定 ID 不变，因此发布时是改名而不是删除重建。改不干净的引用处作为错误返回，不保存。

导出不是独立能力：CLI `zeokeel dsl export`（第 15.2 节）通过 `<app>.dsl.get` 取得 `sources` 后写出 5.3.3 的目录结构。

## 5.18 `Posting`（M5 起，ADR-065）

源对象执行 `on` 中的流转时，在同一事务内按明细（`for`）或源记录本身，对目标对象按 `key` 定位的记录做加减（`increment`）与赋值（`set`）；`reverseOn` 中的流转按台账反向冲销。

```yaml
kind: Posting
metadata: {name: stock_in_post, title: 入库过账}
spec:
  object: stock_in               # 源对象
  on: [confirm]                  # 触发过账的流转
  reverseOn: [reverse]           # 冲销的流转（可选）
  for: lines                     # 组成关系名；省略时对源记录本身过账一次
  where: "line.quantity > 0"     # 可选，bool
  target: stock_balance
  key:                           # 字段集合必须等于目标某个 unique 索引的字段
    item: "line.item"
    warehouse: "self.warehouse"
    batch_no: "line.?batch_no"   # 可空的 key 用 optional 取值；目标索引需 nullsNotDistinct
  create: true                   # 找不到目标时新建；false 时报 422 rule_violated（reason posting_target_missing）
  increment: {qty: "line.quantity"}
  set: {last_in_at: "now"}
```

- 表达式变量：`self`（源记录）、`line`（`for` 的明细行，无 `for` 时不可用）、`user`、`now`、`ref`。
- 目标写入以系统身份进行：执行公式、约束（5.5.12）、汇总、历史（action `posting` / `posting_reverse`）与事件；目标按确定顺序加锁以避免死锁。同一源行重复过账返回 409 `conflict`（reason `already_posted`）。
- 校验：`on` / `reverseOn` 是源对象的流转；`for` 是源对象的组成关系；目标字段存在且不是计算字段；`increment` 的字段为数值类型且不与 `key` 重叠；`key` 不能用加密字段。

## 5.19 `Conversion`（M5 起，ADR-066）

由源单据生成目标单据（例如采购申请 → 采购订单），按明细带出数量并把已转数量回写到源明细，支持部分、多次转换。

```yaml
kind: Conversion
metadata: {name: to_order, title: 生成采购订单}
spec:
  from: purchase_request
  to: purchase_order
  when: "self.status == 'approved'"
  map: {request: "self.id", subject: "self.title"}      # 目标表头字段 ← 表达式
  lines:
    from: lines                  # 源的组成关系
    to: lines                    # 目标的组成关系
    where: "line.quantity - line.converted_qty > 0"
    quantity: {source: quantity, converted: converted_qty, target: quantity}
    map: {item_name: "line.item_name", source_line: "line.id"}
  reverseOn: [cancel]            # 目标对象的流转：执行时冲回已转数量
  ui: {confirmText: 将按未转数量生成订单}
```

- 生成能力 `<app>.<from>.<name>`（mutation，层级同 `update`），输入 `{id, lines?: [{source, qty?}], values?}`，输出 `{object, id, row_version}`；名称占用源对象的动词命名空间（与流转、对象级 `Action` 共享）。
- 授权：源对象上的 `<name>` 动作 + 目标对象的 `create`；目标单据以调用者身份创建，已转数量以系统身份回写，受源明细约束（如 `converted_qty <= quantity`）保护；目标单据删除或执行 `reverseOn` 时冲回。
- 表达式变量：`self`（源记录）、`line`（源明细，只在 `lines.*` 中）、`user`、`now`、`ref`。
- 校验：对象与组成关系存在；`map` 的目标字段存在且不是计算字段；数量字段为数值；目标明细中引用源明细的字段必须映射为 `line.id`。

## 5.20 `Inbound`（ADR-081、082）

入站接口：第三方系统（GitLab、支付、签章、表单平台、MES）或企业邮件网关把请求推送到平台，平台校验后以 `runAs` 身份调用本应用的能力，或产生事件交给流程处理。

```yaml
kind: Inbound
metadata: {name: gitlab_issue, title: GitLab 议题}
spec:
  auth: {type: token, secretRef: gitlab_hook, header: X-Gitlab-Token}
  ipAllowlist: [10.0.0.0/8]          # 可选：CIDR 或单个地址
  accept: json                       # json（默认）| form | text | email
  maxBodyBytes: 262144               # 默认 256 KiB，上限 1 MiB
  rateLimit: 60                      # 每分钟次数（按接口，进程内），默认 60
  when: "request.headers['x-gitlab-event'] == 'Issue Hook'"
  dedupe: "string(request.body.object_attributes.id)"
  runAs: system                      # system（默认）或服务账号用户名
  call:
    capability: itsm.ticket.create   # 本应用的能力
    args: "{'title': request.body.object_attributes.title, 'source': 'gitlab'}"
  response: {body: "{'ticketId': result.id}"}
  enabled: true
```

- 地址：正式版 `POST /hooks/<app>/<name>`，测试版 `POST /hooks/<app>/<name>/test`（测试版没有同名密钥时使用正式版的密钥）。
- `auth`（必填，不提供无鉴权模式）：
  - `type: hmac`：`header`（签名所在请求头，必填）、`algorithm` sha1 / sha256（默认）/ sha512、`encoding` hex（默认，大小写不敏感）/ base64、`prefix`（如 `sha256=`）、`payload` body（默认）/ timestamp_body（签名内容为 `<时间戳>.<body>`，时间戳取 `timestampHeader`，与服务器时间相差 ≤ 300 秒）；
  - `type: token`：共享令牌在请求头 `header`（默认 `X-Token`）或查询参数 `query` 中（二者择一），可带 `prefix`（如 `Bearer `），常量时间比较；
  - `secretRef` 为应用密钥名（第 4.6.2 节，用途 `inbound`）。
- `accept: email` 时请求体为原始邮件（`Content-Type: message/rfc822`），解析为 `request.email`：`{messageId, inReplyTo, references, from: {name, address}, to, cc, subject, text, html, date, attachments: [{name, contentType, size}], truncated}`。`subject` 最多 200 字符（超出时截断并以 "…" 结尾，可直接作为记录标题，ADR-089）；`text` 优先取 text/plain，只有 HTML 时取其纯文本，最多 5000 字符；`html` 经净化；附件只有元数据。字符集支持 UTF-8、GBK / GB18030、Big5 等（ADR-082）。空值的键不出现（用 `has()` 判断）。
- 处理顺序：接口存在且启用（否则 404）→ 频率（429）→ IP 白名单（403）→ 请求体大小（413）→ 鉴权（401）→ 解析（`accept` 不符 400）→ `when`（为假返回 202 `{ignored: true}`）→ `call` 或 `emit`。
- `call` 与 `emit: {}` 恰好一个：
  - `call`：以 `runAs` 身份（`ChannelWorkflow`，`ClientID = inbound:<稳定 ID>`）调用本应用能力，约束同流程中的 `call: zeokeel`（能力存在、`Expose.MCP`、query 或 `Idempotent`、不需要人工确认）。`args` 为 CEL（结果为 map）。响应 200，响应体为 `response.body` 的求值结果（可用 `result`），缺省为 `{ok: true}`；能力返回错误时按第 10.8 节的状态码返回统一错误结构。
  - `emit`：写 outbox 事件 `com.zeokeel.inbound.received`（5.7.2），返回 202 `{eventId}`；流程用 `schedule.on` 订阅。`emit` 不能带 `response`。
- `dedupe`（CEL，结果为字符串）：幂等键 `hex(sha256("inbound:" ‖ 稳定 ID ‖ ":" ‖ 值))`。`call` 模式作为 `idempotency_key` 传入（重复请求按第 10.7 节重放）；`emit` 模式的事件 ID 为 `UUIDv5(幂等键)`，重复请求返回 200 `{duplicate: true, eventId}`。
- 每次投递写入 `inbound_log`（第 4.6 节）；鉴权失败等被拒绝的请求按接口每秒最多记 1 条。
- 校验（5.16）：第 5 步检查 `secretRef` 为 api_name、hmac 必须有 `header`、`timestamp_body` 必须有 `timestampHeader`、token 的 `header` 与 `query` 不能同时出现且不能带 hmac 专用键、`ipAllowlist` 为 CIDR 或地址、`runAs` 为 `system` 或用户名、`call` / `emit` 恰好一个、被调用能力属于本应用且不是隐藏对象的能力；第 6 步检查 `when`（bool）、`dedupe`（string）、`call.args`（map）、`response.body`（任意）。

## 5.21 `PublicForm`（ADR-086）

公开表单：外部人员（访客、外包人员、客户）无需账号即可提交，平台以 `runAs` 身份创建一条对象记录；可凭签名链接查看进度。

```yaml
kind: PublicForm
metadata: {name: repair, title: 设备报修}
spec:
  object: ticket
  form: ticket_portal              # 可选：同一对象、purpose 含 create 的 Form，作为布局
  fields: [title, location, description, contact_name, contact_phone, reporter_email, attachments]
  defaults: {source: "'portal'", priority: "'p3'"}   # CEL，覆盖提交值
  identity: {mode: email, emailField: reporter_email}  # none（默认）| email：提交前验证邮箱
  runAs: system
  antiSpam: {proofOfWork: 16, honeypot: true, minSeconds: 3, perIpPerHour: 10, perDay: 500}
  until: 2027-06-30                # 可选：截止日期（含当天，应用时区）
  intro: 请写明设备位置与故障现象。
  submitLabel: 提交报修
  success: 已收到，编号 {code}，进度会发到你的邮箱。   # {字段名} 替换为新记录的值（枚举为标题）
  status: {fields: [code, status, resolution], days: 180}
  enabled: true
```

- 地址：页面 `/p/<app>/<name>`（第 12.13 节），只在正式版提供。数据接口见第 11.11 节。
- `fields`：可填写字段的白名单，只能是 text、longtext、integer、decimal、money、percent、boolean、date、datetime、time、enum、multienum、email、phone、url、file、multifile；不能是人员、部门、关联、富文本、json、自动编号、公式、汇总、只读字段或系统列。对象的必填字段不在 `fields` 也不在 `defaults` 中时警告。
- `defaults`：字段 → CEL（变量 `request = {remoteIp, values, email?}`），求值结果覆盖提交的同名值；键必须是对象字段。
- `identity.mode: email` 时 `emailField` 必须是 `fields` 中的 email 字段；提交前发送 6 位验证码到该邮箱，提交时校验。
- `antiSpam`：`proofOfWork`（工作量证明难度，前导零位数 0–22，默认 16）、`honeypot`（默认 true）、`minSeconds`（从打开页面到提交的最短秒数，默认 3）、`perIpPerHour`（默认 10）、`perDay`（每天总数，默认 500）。
- `status.fields`：进度页显示的字段（可含 `created_at`、`updated_at`），`days` 为链接有效天数（默认 180）。不给出时没有进度页。
- 校验（5.16）：第 5 步检查对象存在且不是外部对象、字段白名单、`defaults` 的键、身份字段、`form` 属于同一对象且用于创建、进度字段存在、`success` 中的 `{字段}` 存在；第 6 步检查 `defaults` 的表达式。

## 5.22 `PrintTemplate`（ADR-087）

把一条或多条记录排成可打印的正式单据（采购订单、报销单）或标签。模板是 HTML，用 Go `html/template` 语法取值，输出经 HTML 净化；纸张用 CSS Paged Media（`@page`）描述。

```yaml
kind: PrintTemplate
metadata: {name: purchase_order_print, title: 采购订单}
spec:
  object: purchase_order
  mode: record                   # record：每条记录一页起（默认）；list：多条记录排在一个文档中（标签、清单）
  paper: {size: A4, orientation: portrait, margin: "14mm 12mm"}   # size：A3 | A4 | A5 | Letter | <宽>x<高>mm
  expand: [supplier]             # 需要展开的 ref 字段（≤ 5）：模板中可用 .record.supplier.<字段>
  lines: [lines]                 # 组成关系（≤ 5）：模板中为 .lines.<关系名>（每张单据 ≤ 200 行）
  roles: [buyer, manager]        # 可选：只对这些角色显示（仍需对象读权限）
  css: |                         # ≤ 16 KB；不允许 @import、外部 url()（只允许 data:）、expression()
    .po-parties { display: flex; }
  body: |                        # ≤ 64 KB
    <div class="zk-header"><span class="zk-company">{{.company}}</span>{{barcode .record.code}}</div>
    <h1>采购订单</h1>
    {{range $i, $l := .lines.lines}}<tr><td>{{seq $i}}</td><td>{{$l.item_name}}</td><td>{{money $l.subtotal}}</td></tr>{{end}}
    合计（大写）：{{rmb .record.amount}}
  watermark: "{{.company}} 内部资料"   # 可选，每页斜置水印；只能用 .company、.user、.now
```

- 数据：`record` 模式为 `.record`（当前记录）与 `.lines`；`list` 模式为 `.records`（每项同 `.record`，不含明细）。公共变量：`.company`（平台设置 `site.name`）、`.user`（打印人 `{id, name}`）、`.now`。ref 字段为 `{id, title}`（`expand` 后含目标的全部可读字段），人员 / 部门字段为 `{id, name}`，模板中的 `.record.<ref>.<字段>` 由后端自动按 `<ref>.<字段>` 投影读取。全部数据按调用者权限读取：不可读的记录不打印，不可读的字段为空。
- 函数：`date`、`datetime`（按应用时区）、`money`（千分位两位小数）、`number`、`percent`、`rmb`（人民币大写，如 "壹仟贰佰叁拾肆元伍角整"）、`label`（枚举取标题）、`seq`（从 1 开始的序号）、`sum`（对明细求和）、`default`、`link`（记录的完整网址）、`barcode`（Code 128，SVG）、`qrcode`（SVG）、`pagebreak`。条码与二维码由平台生成，不依赖外部服务；值为空时不输出。
- 内置样式类：`zk-header` / `zk-company`（单据抬头）、`zk-title`、`zk-meta`（单号、日期一行）、`zk-num`（右对齐数字）、`zk-total`（合计行）、`zk-sign`（签字栏，子元素自动加下划线）、`zk-footer`（单据末尾的打印人与时间）、`zk-pagebreak`、`zk-watermark`。表格默认带细边框，跨页时每页重复表头、行不拆开；`record` 模式每条记录从新的一页开始。
- 生成能力 `<app>.<obj>.print`（第 10.4.1 节）。对象有流转或对象级 `Action` 名为 `print` 时报错。
- 校验（5.16 第 5 步）：对象存在；`expand` 为 ref 字段；`lines` 为组成关系；`roles` 存在；CSS 规则；模板可解析且只用上述函数；引用对象不存在的字段时警告。
