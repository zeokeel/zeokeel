---
title: 应用平台
description: 用一份声明式 DSL 定义业务应用；每个功能都是能力，同时以 HTTP 和 MCP 暴露；权限在数据层执行；在线迁移不停机；编译器级的检查器。
lead: 应用平台是全公司共用的底座。CRM、OA、报销、采购、工单、项目……这些都是底座上的应用，所有员工、助理和外部 Agent 在同一套规则下读写同一份数据。一个应用由一份 DSL 定义，平台负责建库建表、业务规则、权限、界面和 MCP 工具。
toc: true
---

## 一个应用就是一份 DSL

一个应用的 DSL 由若干资源组成：

| kind | 内容 |
|---|---|
| `Application` | 应用全局设置：时区、MCP 接入阶段、保留期等 |
| `Object` | 业务对象：字段、关系、校验、公式、汇总、状态机、索引、语义描述 |
| `Role` | 角色与权限：功能权限、数据范围、字段权限、动作条件 |
| `Workflow` | 自动化流程（事件、定时触发） |
| `Approval` | 审批：顺序、会签、或签、条件分支、转交、加签、超时 |
| `Action`、`Script` | 自定义动作与脚本（JavaScript，受限沙箱） |
| `Form`、`View`、`Navigation` | 表单、列表 / 看板 / 日历 / 仪表盘 / 详情、菜单 |
| `Prompt` | MCP 提示词模板 |

下面是一个商机对象的节选：字段、跨对象汇总、公式、校验规则和状态机都写在同一处。

```yaml
apiVersion: {{< brand apiGroup >}}/v1
kind: Object
metadata:
  name: opportunity
  title: 商机
  description: 一次潜在的销售机会，从线索确认到赢单或输单
spec:
  titleField: name
  schema:                            # JSON Schema 2020-12
    type: object
    required: [name, customer]
    properties:
      name:     {type: string, title: 商机名称, maxLength: 200}
      customer: {type: string, format: uuid, title: 客户, x-{{< brand id >}}-ref: {object: customer}}
      discount: {type: number, title: 折扣, minimum: 0, maximum: 1, x-{{< brand id >}}-type: percent}
      reason:   {type: string, title: 折扣理由, maxLength: 500}
      stage:
        type: string
        title: 阶段
        oneOf:
          - {const: lead, title: 线索}
          - {const: quoting, title: 报价}
          - {const: won, title: 赢单}
          - {const: lost, title: 输单}
      lines_total:                   # 跨对象汇总
        type: string
        title: 明细合计
        readOnly: true
        x-{{< brand id >}}-type: money
        x-{{< brand id >}}-rollup: {relation: lines, aggregate: sum, field: subtotal}
      total:                         # 同行公式（CEL）
        type: string
        title: 成交金额
        readOnly: true
        x-{{< brand id >}}-type: money
        x-{{< brand id >}}-formula: "self.lines_total * (1.0 - (has(self.discount) ? self.discount : 0.0))"
    x-{{< brand id >}}-validations:           # CEL 校验规则
      - rule: "!has(self.discount) || self.discount <= 0.3 || (has(self.reason) && size(self.reason) > 0)"
        message: 折扣超过 30% 必须填写理由
        fieldPath: .reason
  relations:
    lines: {object: opportunity_line, field: opportunity, title: 商机明细}
  stateMachine:
    field: stage
    initial: lead
    transitions:
      - {name: quote, title: 报价, from: [lead], to: quoting, guard: "self.lines_total > 0.0"}
      - name: win
        title: 赢单
        from: [quoting]
        to: won
        approval: {name: big_deal_approval, when: "has(self.total) && self.total > 100000.0"}
      - {name: lose, title: 输单, from: ["*"], to: lost}
```

定义了对象，平台自动生成列表、表单、详情页，以及 `opportunity_query`、`opportunity_get`、`opportunity_create`、`opportunity_win` 等能力。DSL 只需要描述与默认不同的部分。

平台内置 12 个按部门分类的完整模板（含 CRM、OA），包含对象、角色、流程、视图、表单、报表和示例数据，可以直接用，也可以让 AI 在模板上修改。

## 说需求，AI 生成 DSL

配置 AI 模型后，新建应用的首要入口是“描述你的业务需求”。构建助手读取当前 DSL，有歧义时先提问，然后以资源级修改提议的形式输出，每项提议可以单独接受或撤销。

在很大的应用里，助手先读大纲、按路径分段读取，再按路径修改，不整份重写；改名时按检查器找出所有引用处一并改掉。

没有配置 AI 时，模板库和分步向导是主入口，功能完整可用。客户也可以用自己的 Claude、Cursor 或内部 Agent，通过 MCP 调用 `dsl_*`、`migration_*` 能力修改应用。

## 检查器：过了检查就能运行

检查器按编译器的标准设计，覆盖结构、类型、引用、表达式、状态可达性、规则冲突，最后一步按运行时链路把草稿真正编译一遍。目标是：通过检查的 DSL 一定能运行，运行时失败只留给数据和环境类原因。

- 一次报出全部错误，不是改一个报一个；
- 每条诊断带资源 ID、资源内行号、实际值、候选值、修改建议和可直接应用的修复操作；
- AI 生成的草稿检查失败时，诊断交回模型修正；
- 大应用按资源缓存检查结论，只改一个对象时只重查受影响的部分；发布时做完整检查。

检查器有一套正负用例库和语义变异测试，并每天做模糊测试。

## 先试后发

每个应用有一个测试版：独立的 schema、独立的数据，运行当前草稿。可以一键生成示例数据、清空数据，邀请同事按真实角色试用。测试版有独立的 MCP 端点，外部 Agent 也能在测试版里试用。确认没问题后再发布到正式版。

## 在线迁移，业务不停机

修改应用结构（加字段、改名、改类型、删字段）时，平台生成迁移计划：

| 风险 | 示例 | 发布要求 |
|---|---|---|
| 低 / 中 | 加字段、改界面、流程与审批、改名 | 应用管理员在确认页确认 |
| 高 | 删除字段或对象、修改行级权限、有损类型变更 | 确认；涉及的小表迁移前自动备份，大表要求确认已有外部备份 |
| 严重 | 计划风险为严重的发布 | 确认时还要重新认证 |

- **预检**：只读检查重复值、空值、悬空引用、外部依赖、结构漂移，有问题就阻止发布并列出样例；
- **预演**：DDL 先在临时 schema 中执行一遍；
- **分阶段执行**：扩展 → 在线 → 切换 → 回填 → 收缩，每一步可续跑、可中止，迁移期间应用照常可用；
- **稳定 ID**：对象和字段有稳定的内部 ID，改名时物理列随之改名，不删列重建；
- **回收站**：删除的字段、对象先进回收站，默认保留 30 天；
- **回滚**：以旧版本 DSL 为目标再做一次迁移。

## MCP 原生：每个功能都是能力

每个能力有 ID、输入输出 Schema、风险等级和确认策略，同时以 HTTP 接口和 MCP 工具暴露。平台自己的前端也只调用这些能力。

| 范围 | 能力示例（MCP 工具名） |
|---|---|
| 业务数据（由 DSL 生成） | `customer_query`、`opportunity_get`、`opportunity_aggregate`、`opportunity_create` |
| 业务动作 | 流转如 `opportunity_win`；自定义动作；`approval_decide` |
| 应用配置 | `dsl_get`、`dsl_draft_save`、`dsl_draft_validate`、`dsl_draft_plan`、`dsl_publish` |
| 附件 | `file_upload`、`file_get`、`file_extract_text` |
| 目录工具 | `catalog_search`、`catalog_describe`、`catalog_invoke` |
| 平台管理 | `app_create`、`user_create`、`role_bind`、`audit_query` |

**端点**：`/mcp/platform` 是平台能力，`/mcp/apps/<应用 key>` 是单个应用的能力。每个端点是独立的 OAuth 资源，令牌只能用于申请时的那个端点。协议版本为 MCP 2026-07-28（无状态 Streamable HTTP）。

**渐进式披露**：常用的查询类能力直接列出；写操作、DSL 与迁移等默认不列出，Agent 用 `catalog_search` 找到、`catalog_describe` 取完整定义、`catalog_invoke` 调用，避免一次给模型几百个工具。

**逐阶段开放**：新应用默认只对 MCP 开放只读能力。管理员按 `off` → `readonly` → `write_confirm`（所有写操作都要人工确认）→ `write` 逐步放开，还可以限制某个 OAuth 客户端的最高阶段，例如外部 Agent 最多只读。

**面向模型的错误**：例如“无权访问字段 salary”“stage 只能取以下值……”，附带修正提示。

## 业务逻辑

| 场景 | 实现方式 |
|---|---|
| 校验、联动、计算、汇总 | CEL 表达式（前端用同一套规则即时反馈，后端结果为准） |
| 状态流转 | 状态机：守卫、必填字段、带审批的流转 |
| 通知、自动建单、定时提醒 | 自动化（Open Workflow） |
| 多级审批 | 审批：顺序、会签、或签、条件分支、超时、SLA、工作日历 |
| 复杂算法 | 脚本（受限沙箱，只能通过能力访问数据，仍走权限与规则管道） |

同一事件触发的流程链深度上限 5 层，避免自动化互相循环触发。进行中的流程实例绑定启动时的 DSL 版本，每次执行保留完整的步骤记录。

## 权限

| 层级 | 示例 |
|---|---|
| OAuth scope | 某个 Agent 只被授权读 CRM；最终权限 = scope 与用户角色的交集 |
| 工具级 | 销售角色看不到 `opportunity_delete` 工具 |
| 对象级 | 能读合同，不能修改 |
| 行级 | 只看自己及下属负责的客户 |
| 字段级 | 手机号不返回，金额只读 |
| 动作条件 | 折扣超过 20% 的商机只有销售经理能赢单 |
| 附件 | 跟随关联记录和字段 |

行级条件编译成 SQL 注入查询，PostgreSQL 行级安全兜底。界面按权限自动隐藏无权字段和按钮，后端仍完整校验。详见[安全与权限](/security/)。

## 界面

界面全部由 DSL 渲染，基于 Ant Design 6：列表、表单、详情、看板、日历、仪表盘、审批中心。每个应用有独立的地址和外壳（名称、logo、主题色、导航），终端用户只看到应用本身。移动端是 H5，复用同一套描述。

界面上的按钮就是能力：点击“赢单”和 Agent 调用 `opportunity_win` 走同一个能力。

## 数据与集成

- **BI**：应用可以开启只读 BI 视图，企业用 SQL 或 BI 工具通过专用只读角色查询；
- **导入导出**：Excel / CSV 导入导出、附件、回收站、全文检索；
- **应用导出导入**：一个应用的 DSL、数据和附件打成一个包，可以在测试环境和生产环境之间整体迁移；
- **跨应用引用**：读取时以当前用户身份经过对方应用的权限检查，不直接跨库查询；应用之间通过事件联动；
- **Webhook 与开放 API**：外部系统用 OAuth 客户端凭据对应的服务账号调用能力，单独授权、完整审计。
