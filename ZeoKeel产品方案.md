# ZeoKeel 产品方案

版本：v0.3 · 日期：2026-12-10

> 本文是产品方案（为什么做、做什么）。技术规格以 `docs/spec/` 为准，两者冲突时以规格为准。

---

## 1. 产品概述与定位

ZeoKeel 是一个**企业内部署、MIT 协议开源**的业务应用平台。核心思想是：**DSL 就是应用本身，数据库是唯一的事实来源，MCP 是唯一的能力接口。**

- 创建一个应用，就是创建一个逻辑上独立的数据库（物理上是同一个 PostgreSQL 库中属于该应用的一组 schema），并用 DSL 描述它的全部内容：数据模型、业务规则、权限、界面、MCP 工具。
- 界面全部由 DSL 渲染。
- 所有功能都原生以 MCP 工具提供。人用的界面和 Agent 调用的是同一套能力。

**一句话定位：** 企业自己部署的、给 Agent 和人共同使用的应用平台。CRM、OA、项目管理、HR 等系统都是平台上的应用。

**不做的事：** 不做 SaaS，不做多租户，不绑定任何大模型厂商。

**要解决的问题：**

- 企业希望让 Claude、Cursor、内部 Agent 安全地读写业务数据，但现有系统没有细粒度的 AI 访问控制和审计。
- 直接把数据库暴露成 MCP 工具，大模型不理解业务语义，还会绕过审批、状态流转等业务规则。
- 传统低代码平台和 SaaS 定制成本高，需求变更依赖实施人员；SaaS 又满足不了数据不出内网的要求。

**核心能力：**

1. 一个应用 = 一个逻辑数据库，DSL 完整定义应用
2. 能力注册表：所有功能都是能力，同时以 MCP 工具和 HTTP 接口暴露，界面和 Agent 共用
3. 功能权限 + 行级 + 字段级权限 + 动作条件，在数据层强制执行，数据库 RLS 兜底
4. 内置 OAuth 2.1 授权服务器，对接企业 IdP，Agent 始终代表真实用户操作
5. 配置化的业务逻辑层：校验、计算、状态机、自动化、审批、脚本
6. DSL 驱动的界面渲染：PC 先行，移动端 H5、对话内 UI（MCP Apps）后续共用同一份描述
7. AI 生成配置：用户说需求，AI 生成 DSL 变更，校验、生成迁移计划后由人确认发布
8. 单二进制 + PostgreSQL 19，支持离线内网部署

---

## 2. 设计原则

1. **DSL 即应用。** 对象、规则、权限、界面、工具全部由 DSL 定义，平台是 DSL 的运行时。
2. **数据库是唯一事实来源。** DSL、版本、脚本、流程实例、审计全部存在数据库中。文件导出只是交换格式。
3. **MCP 原生。** 每个功能只定义一次，作为能力注册；界面不调用任何私有接口，从结构上保证 "界面能做的，Agent 都能做"。
4. **一条写入路径。** 界面、MCP、脚本、自动化的写操作都走同一条管道，规则和权限只实现一次，无法被绕过。
5. **权限在数据层执行，不靠提示词。**
6. **业务动作优先于 CRUD。** 大模型调用 `opportunity_win`（赢单流转），而不是直接修改 `stage` 字段；状态字段只能通过流转修改。
7. **AI 生成配置，不生成代码。** DSL 可校验、可预演、可回滚、可翻译成人话。
8. **硬规则 + 软逻辑。** 合规、资金、权限用确定性规则；需要判断力的逻辑交给 Agent，在规则划定的边界内执行。
9. **最少外部依赖。** 运行时只依赖 PostgreSQL（附件可选 S3）；所有依赖必须是 MIT 兼容的宽松协议。

---

## 3. 市场与竞品分析

已有产品各自覆盖一部分能力，没有一家同时做到 "私有化开源 + DSL 即应用 + MCP 原生 + 细粒度权限"。以下是截至 2026 年中的了解，正式立项前需要再核实最新进展。

| 类别 | 代表产品 | 已做到 | 缺失 |
|---|---|---|---|
| 数据库 → MCP 工具 | Google MCP Toolbox for Databases、Supabase MCP、Microsoft Data API builder、DreamFactory、Hasura/PromptQL | 把表或 SQL 暴露为工具 | 偏开发者，缺业务语义和界面，权限模型弱 |
| 开源低代码/多维表格 | NocoDB、Teable、Baserow、Directus、Appsmith、amis | 可私有化，有建模和界面能力，部分开始提供 MCP | MCP 是附加功能；业务规则、行级权限、OAuth 弱 |
| 商业低代码 | 飞书多维表格、明道云、简道云、宜搭 | 业务能力强 | 以 SaaS 为主，非开源，AI 接入有限 |
| MCP 网关 | IBM ContextForge、Microsoft MCP Gateway、Docker MCP Gateway、Kong/Higress、Obot | 聚合第三方 MCP，统一鉴权与审计 | 不涉及数据和业务 |
| 传统 CRM/OA | Salesforce、销售易、纷享销客、泛微、致远 | 业务功能完整 | 非 AI 原生，定制成本高 |

**机会：** 一个开源、可私有化、AI 原生的业务应用平台。

---

## 4. 总体架构

```
┌──────────────────────── 一个 Go 二进制 zeokeel（企业内网部署）────────────────────────┐
│                                                                                  │
│   MCP 端点（Bearer token）              HTTP 接口（浏览器会话 Cookie）               │
│   /mcp/platform  /mcp/apps/{app}        /api/call/{能力}  ← 前端只调用同一套能力      │
│   （聚合端点 /mcp 为远期）                Web 前端：静态文件，内嵌在二进制里            │
│        │                                     │                                    │
│   能力注册表 + 调用管道：每个功能 = 一个能力（名称 + 输入输出 Schema + 风险 + 确认策略）  │
│   scope · 应用 MCP 阶段 · 输入校验 · 权限 · 限流 · 人工确认 · 幂等 · 审计              │
│        │                                                                          │
│   领域组件：数据（查询编译 + 写入管道）· 权限 · 流程与审批 · DSL 与迁移引擎 ·           │
│            平台（用户、组织、应用）· 附件与检索 · AI 配置助手（可选）                  │
│   内置 OAuth 2.1 授权服务器 · 对接企业 IdP                                          │
│   后台 worker（同进程，可拆分）：任务队列 · 定时器 · outbox 投递 · 回填 · 清理 · 组织同步 │
└───────────────┬────────────────────────────────────────────┬─────────────────────┘
                │                                            │
   PostgreSQL 19（企业自有，可主从/集群）                   附件存储
   一个数据库 zeokeel                                       默认：本地磁盘
   ┌───────────────────┬────────────────────┬──────┐       可选：S3 兼容存储
   schema platform      应用 crm 的 schema 组   应用 oa …
   用户、组织、角色      app_crm      业务表
   应用注册表            app_crm_sys  DSL + 版本、流程实例、
   OAuth、确认、任务队列              附件元数据、审计
   平台审计              app_crm_trash 回收站
                        app_crm_bi   BI 视图（可选）
```

组件划分、依赖层次和一次请求的完整链路见规格第 3 章。

---

## 5. 应用模型：一个应用 = 一个数据库

### 5.1 物理形态

产品理念是 "一个应用就是一个数据库"。为了让应用之间能引用平台的用户、部门，并共用一个连接池，**逻辑上**每个应用是独立的数据库（独立的 schema、PG 角色、权限、导出单位），**物理上**是同一个 PG 数据库中属于该应用的四个 schema：

| schema | 内容 |
|---|---|
| `app_<key>` | DSL 生成的业务表 |
| `app_<key>_sys` | 应用的系统表：DSL 版本、迁移记录、流程与审批实例、附件元数据、审计等 |
| `app_<key>_trash` | 回收站中的表、迁移前备份 |
| `app_<key>_bi` | BI 只读视图（开启 BI 时创建） |

每个应用还有自己的一组 PG 角色（`zeokeel_app_<key>_owner` / `_migrator` / `_rw` / `_bi`）。"每个应用独立 PG database" 的模式 MVP 不实现，运行时通过 "应用存储定位器" 访问应用，为以后留出扩展点。同一 PG 集群只允许一套部署。详见规格第 4 章与第 19 章 ADR-002、ADR-013。

### 5.2 应用自包含

DSL 存在应用自己的系统表里，不放在平台库：

- 导出一个应用（`zeokeel app export`）= 该应用的 DSL + 数据 + 附件，打成一个包；规则、数据都包含在内；
- 应用可以在测试环境和生产环境之间整体迁移，也可以复制成模板；
- 删除一个应用不影响其他应用。

平台库（schema `platform`）只保存跨应用共享的内容：用户、组织、用户组、平台角色、应用注册表、IdP 配置、OAuth 客户端和令牌、平台设置、确认记录、任务队列、平台审计。

### 5.3 存储模型：真实的表和列

DSL 中的对象直接生成真实的表和列，不使用 EAV 通用存储：

- 性能、索引、约束、RLS 都直接使用 PG 原生能力；
- 企业可以用 SQL 或 BI 工具查询数据：通过应用的 BI 视图（`app_<key>_bi`）和专用的只读登录角色，不直接读业务表（规格第 6.18 节）。

### 5.4 DDL 迁移引擎

这是 "应用 = 数据库" 带来的最大技术难点，平台自研（规格第 6 章）：

- 对象和字段有**稳定的内部 ID**。改名时物理列随之改名，旧名在别名保留期内继续可用，不删列重建；
- 每个变更按风险分级（低 / 中 / 高 / 严重），发布前生成迁移计划，经预检（只读检查重复值、空值、悬空引用等）和预演（在临时 schema 中执行 DDL）后由人确认；
- 迁移分阶段执行（扩展 → 在线 → 切换 → 回填 → 收缩），业务在迁移期间不停机；能在事务内完成的步骤在事务内执行，每一步可续跑、可中止；
- 删除字段、对象先进回收站，保留期（默认 30 天）过后再真正删除；
- 高风险迁移自动备份涉及的小表；大表要求确认已有外部备份；
- 回滚 = 以旧版本 DSL 为目标的一次新迁移；
- 每次迁移记录在应用的迁移历史表中，可追溯。

### 5.5 跨应用引用

- **用户和组织**：统一在平台库，所有应用都可以引用。
- **跨应用对象引用**：在字段上声明 `x-zeokeel-ref: {app: crm, object: customer}`。读取时通过对方应用的 `get` 能力取数，**同样以当前用户身份经过对方应用的权限检查**，不直接跨库查询，也不建外键。
- **不支持跨应用事务**：应用之间通过事件联动。

---

## 6. DSL：应用的完整定义

DSL 不自创格式，而是由公开标准组合而成，平台语义只放在标准留出的扩展点（`x-zeokeel-*` 关键字、`<api-group>/` 注解）。这样可以直接用现成的编辑器、校验器和 SDK，也能跟着标准一起升级（规格第 5 章、ADR-003）。

| 层 | 采用的标准 |
|---|---|
| 资源封装与版本 | Kubernetes 资源模型约定（KRM）：`apiVersion` / `kind` / `metadata` / `spec` |
| 数据模型与字段校验 | JSON Schema 2020-12（同一份 Schema 用于 MCP 工具的输入、前端表单、前后端校验） |
| 表达式 | CEL（校验、计算、守卫、行级条件、界面显隐） |
| 业务规则写法 | 参照 Kubernetes CRD 的 `x-kubernetes-validations`，平台写作 `x-zeokeel-validations` |
| 流程与自动化 | Open Workflow 1.1.0（平台只支持 CEL 表达式，是受限子集实现） |
| 事件 | CloudEvents 1.0.2 |
| 表单布局 | JSON Forms UI Schema |

`apiVersion` 的组名不写死在产品中，由部署时的 `zeokeel init --api-group <企业域名>` 确定，之后不可修改；导入其他部署的 DSL 时自动改写为本部署的组名。

一个应用的 DSL 由若干资源组成：

| kind | 内容 |
|---|---|
| `Application` | 应用全局设置：时区、MCP 接入阶段、保留期等 |
| `Object` | 业务对象：字段、关系、校验、公式、汇总、状态机、索引、语义描述 |
| `Role` | 角色与权限：功能权限、数据范围、字段权限、动作条件 |
| `Workflow` | 自动化流程 |
| `Approval` | 审批流程 |
| `Action`、`Script` | 自定义动作与脚本 |
| `Form`、`View`、`Navigation` | 表单布局、列表 / 看板 / 日历 / 仪表盘等视图、菜单 |
| `Prompt` | MCP 提示词模板 |
| `Connector` | 外部 HTTP 接口（P1） |

**语义层：** 每个资源、字段、枚举值都有标题和自然语言描述，直接生成 MCP 工具描述，决定大模型能否用对工具。

**版本管理：** DSL 全部版本化，支持草稿、校验、迁移计划、发布、版本历史；回滚 = 发布旧版本。可以导出成 YAML 目录放进 Git 评审，再导入回数据库（保留注释和键顺序）。

**示例（节选，完整写法见规格第 5 章）：**

```yaml
apiVersion: paas.example.com/v1      # 组名由 zeokeel init --api-group 决定
kind: Object
metadata:
  name: opportunity
  title: 商机
  description: 一次潜在的销售机会，从线索确认到赢单或输单
  # 稳定 ID（metadata.id、x-zeokeel-id）首次保存草稿时由平台生成，此处省略
spec:
  titleField: name
  schema:                            # JSON Schema 2020-12
    $schema: https://json-schema.org/draft/2020-12/schema
    type: object
    required: [name, customer]
    properties:
      name:     {type: string, title: 商机名称, maxLength: 200}
      customer: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: customer}}
      discount: {type: number, title: 折扣, minimum: 0, maximum: 1, x-zeokeel-type: percent}
      reason:   {type: string, title: 折扣理由, maxLength: 500}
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
      lines_total:                   # 跨对象汇总
        type: string
        title: 明细合计
        readOnly: true
        x-zeokeel-type: money
        x-zeokeel-rollup: {relation: lines, aggregate: sum, field: subtotal}
      total:                         # 同行公式（CEL）
        type: string
        title: 成交金额
        readOnly: true
        x-zeokeel-type: money
        x-zeokeel-formula: "self.lines_total * (1.0 - (has(self.discount) ? self.discount : 0.0))"
      contract_file:
        type: string
        format: uuid
        title: 合同扫描件
        x-zeokeel-type: file
        x-zeokeel-file: {accept: [application/pdf], maxSize: 20MiB}
    x-zeokeel-validations:            # CEL 校验规则
      - rule: "!has(self.discount) || self.discount <= 0.3 || (has(self.reason) && size(self.reason) > 0)"
        message: 折扣超过 30% 必须填写理由
        fieldPath: .reason
  relations:
    lines: {object: opportunity_line, field: opportunity, title: 商机明细}
  stateMachine:
    field: stage
    initial: lead
    transitions:
      - {name: qualify, title: 确认需求, from: [lead], to: requirement}
      - {name: quote, title: 报价, from: [requirement], to: quoting, guard: "self.lines_total > 0.0"}
      - name: win
        title: 赢单
        from: [quoting, negotiating]
        to: won
        requiredFields: [contract_file]
        approval: {name: big_deal_approval, when: "has(self.total) && self.total > 100000.0"}
      - name: lose
        title: 输单
        from: ["*"]
        to: lost
        input:                       # 流转时额外输入的参数
          type: object
          required: [lost_reason]
          properties:
            lost_reason: {type: string, title: 输单原因}
  mcp:
    tier: extended                   # core | extended | hidden，见第 8.3 节
---
apiVersion: paas.example.com/v1
kind: Workflow                       # spec 是一份 Open Workflow 1.1.0 文档
metadata:
  name: on_opportunity_won
  title: 赢单后创建合同并通知财务
spec:
  document: {dsl: '1.1.0', namespace: crm, name: on-opportunity-won, version: '1.0.0'}
  evaluate: {language: cel}
  schedule:
    on:
      one:
        with:
          type: com.example.paas.record.transitioned   # CloudEvents type
          subject: crm/opportunity
          data: {transition: win}
  do:
    - createContract:
        call: zeokeel                 # 调用平台能力
        with:
          capability: crm.contract.create
          args:
            opportunity: ${ event.data.record.id }
            customer: ${ event.data.record.customer }
    - notifyFinance:
        call: zeokeel
        with:
          capability: platform.notification.send
          args:
            toRole: crm/finance
            title: ${ "赢单通知：" + event.data.record.name }
```

审批（`Approval`：顺序、会签、或签、条件步骤、驳回、超时）、角色（`Role`）、表单与视图、提示词等各是独立的资源，写法见规格第 5.6–5.13 节。

---

## 7. 存储：数据库为唯一事实来源

| 内容 | 位置 | 说明 |
|---|---|---|
| DSL 及全部历史版本 | 应用系统表 | 草稿、发布、版本历史；同时保存规范化 JSON 和原始 YAML |
| 业务数据 | 应用业务表 | 真实的表和列 |
| 脚本 | 应用系统表 | 作为 DSL 中的 `Script` 资源保存 |
| 流程实例、审批实例 | 应用系统表 | 实例按启动时的 DSL 版本解释 |
| 任务队列、定时器 | 平台库 | PG 队列（`FOR UPDATE SKIP LOCKED`），不依赖 Redis 等中间件 |
| 审计日志 | 应用系统表 + 平台库 | 按月分区 |
| 全文检索 | 应用系统表 | 应用层中文分词（gse + jieba 词典）+ PG 全文检索，不依赖数据库扩展（P1） |
| 语义检索 | 应用系统表 | pgvector（P2，可选扩展） |
| 附件元数据、权限关联 | 应用系统表 | 见 7.1 |
| 附件内容 | 本地磁盘（默认）/ S3（可选） | 见 7.1 |
| 用户、组织、OAuth、应用注册表 | 平台库 | |
| 密钥 | 平台库（IdP 密钥、令牌签名密钥等）；应用系统表（Webhook、连接器密钥） | 信封加密：数据密钥（DEK）加密数据，主密钥（KEK）加密 DEK；KEK 来自部署配置，不在数据库中 |

### 7.1 附件存储

附件内容不放数据库，**元数据和权限仍在数据库中**，数据库仍然是 "有哪些文件、谁能访问" 的唯一事实来源。详见规格第 13.1 节。

**存储后端：**

| 后端 | 说明 |
|---|---|
| 本地磁盘（默认） | 路径 `<files.local.dir>/apps/<应用 key>/<sha256 前 2 位>/<sha256>`，按内容哈希寻址，同一应用内自动去重 |
| S3 兼容存储（可选） | AWS S3、阿里云 OSS、腾讯云 COS、Ceph、SeaweedFS 等，按应用分前缀 |

两种后端实现同一个存储接口，可以通过 `zeokeel files migrate` 在两者之间迁移。

**附件元数据表（应用系统表）：** 文件 ID、原始文件名、服务端检测的 MIME 类型、大小、SHA-256、存储后端、上传人、上传时间、声明的目标对象和字段、状态（上传中、就绪、孤儿、已删除）、可选的提取文本；记录与文件的关联单独存一张表。

**访问控制：**

- 所有上传下载都经过平台，不直接暴露存储路径；默认走主站同源路径 `/files/*`，可选（推荐）配置独立文件域名；
- 权限跟随关联记录：能看这条记录的这个字段，才能下载对应附件；未关联记录的文件只有上传者可读；
- 先调用能力取得短期有效的签名令牌（下载 60 秒），再凭令牌上传或下载；S3 模式下平台校验后跳转到预签名 URL；
- 下载一律以附件方式返回，并带防 XSS 的响应头；
- 每次下载都记录审计。

**MCP 暴露：**

- 工具：`file_upload`（小文件直接 base64 上传，大文件先取得上传地址和令牌）、`file_get`、`file_extract_text`（P1）；
- 资源（M4 起）：对象 Schema、记录、附件；
- 可选：提取 PDF、Office 文档的文本，写入全文检索（P1），之后可接入语义检索（P2），供 Agent 检索。

**运维要点：**

- 本地模式下，备份 = PG 备份 + 附件目录备份（先数据库后文件）；`zeokeel doctor --after-restore` 检查附件引用完整性；
- 应用导出包含该应用的附件；
- **多实例部署时**，本地模式需要共享文件系统（如 NFS），否则应切换到 S3；
- 孤儿文件定期清理：上传后 24 小时未关联、或关联全部被移除的文件标记为孤儿，7 天后物理删除；
- 支持单文件大小上限、类型白名单（字段级 `accept` 与平台默认白名单）。

---

## 8. MCP 原生：能力注册表

详见规格第 10 章。

### 8.1 核心机制

```
         每个功能只定义一次（一个 "能力"）：
         能力 ID + 说明 + 输入/输出 Schema + 风险 + 确认策略 + 权限 + handler
                                     │
              ┌──────────────────────┼───────────────────────┐
              ▼                      ▼                       ▼
        MCP 适配器              HTTP 适配器                调用管道
   （Claude 等 Agent）       （平台自己的前端，         scope · 应用 MCP 阶段 · 校验 ·
                              /api/call/{能力}）        权限 · 限流 · 确认 · 幂等 · 审计
```

- 前端不调用任何私有接口，只调用注册表中的能力；CI 检查后端只注册允许的路由，前端代码禁止直接发请求，只能经统一的能力客户端；
- 平台能力的 TypeScript 类型在构建时由 JSON Schema 生成；应用能力的 Schema 运行时从 `/api/capabilities` 获取；
- 少数能力有意只在界面暴露（例如确认页的 "确认执行"、OAuth 授权同意、密钥设置），因为它们必须由用户本人在浏览器中完成。

### 8.2 全部功能都是能力

能力 ID 形如 `platform.<领域>.<动作>` 或 `<应用 key>.<对象>.<动作>`。在 MCP 中，工具名是去掉前缀、点换成下划线后的结果：例如应用端点上的 `crm.opportunity.win` 叫 `opportunity_win`，平台端点上的 `platform.user.create` 叫 `user_create`。

| 范围 | 能力示例（工具名） |
|---|---|
| 平台管理 | `app_create`、`app_export`、`app_import`、`user_create`、`role_bind`、`oauth_client_create`、`audit_query`、`job_retry` |
| 应用配置 | `dsl_get`、`dsl_schema`、`dsl_draft_save`、`dsl_draft_validate`、`dsl_draft_plan`、`dsl_publish`、`migration_get` |
| 业务数据（由 DSL 自动生成） | `customer_query`、`opportunity_get`、`opportunity_aggregate`、`opportunity_create`、`opportunity_update`、`opportunity_delete` |
| 业务动作 | 流转如 `opportunity_win`；自定义动作；`approval_decide` |
| 附件 | `file_upload`、`file_get`、`file_extract_text` |
| 目录工具 | `catalog_search`、`catalog_describe`、`catalog_invoke` |

完整能力清单见规格第 10.4、10.13 节。

每个能力有风险等级（低 / 中 / 高 / 严重）和确认策略。平台管理、DSL 发布、批量操作、导入导出需要人工确认；删除应用、漂移修复等严重操作在确认时还要求重新认证。经 MCP 调用时，删除和高风险操作另外需要人工确认。

### 8.3 工具分层与接入阶段

每个能力属于一个层级，决定它在 MCP 中怎么出现：

| 层级 | 在工具列表中 | 用法 |
|---|---|---|
| `core` | 直接列出 | 直接调用。例如对象的 query、get、aggregate，审批待办，附件，目录工具 |
| `extended` | 默认不列出 | 用 `catalog_search` 找到、`catalog_describe` 取完整定义、`catalog_invoke` 调用。例如写操作、DSL 与迁移、角色管理 |
| `hidden` | 不列出，也搜不到 | 只能在界面使用 |

每个应用还有 MCP 接入阶段（DSL 中 `Application.spec.mcp.stage`），用于新应用上线时逐步放开：

| 阶段 | MCP 可用的能力 |
|---|---|
| `off` | 无 |
| `readonly`（新应用默认） | 只读能力 |
| `write_confirm` | 全部，所有写操作都需要人工确认 |
| `write` | 全部，按能力自己的确认规则 |

管理员还可以给某个 OAuth 客户端设置最高阶段（例如外部 Agent 最多只读）。

### 8.4 端点划分

```
/mcp/platform      平台能力（工具列表按用户角色裁剪）
/mcp/apps/{app}    单个应用的能力
/mcp               聚合入口：只有目录工具（远期，P2）
```

每个端点是一个独立的 OAuth 资源，令牌只能用于申请时的那个端点。

### 8.5 MCP 原语映射

协议版本为 MCP 2026-07-28（无状态 Streamable HTTP），同时接受 2025-11-25 及更早客户端的无状态请求。

| MCP 原语 | 用途 |
|---|---|
| Tools | 所有操作 |
| Resources（M4） | 对象 Schema、记录、附件 |
| Prompts（M4） | 应用在 DSL 中定义的提示词模板 |
| 订阅（M4） | 工具列表变化通知 |
| Elicitation（URL 模式） | 需要人工确认时，引导用户打开平台的确认页；确认只能在平台页面上由本人完成，不用 form 模式 |
| Structured output | 所有工具声明 `outputSchema` |
| 长任务 | 导入、导出、批量操作返回任务 ID，用 `job_get` 查询进度；MCP Tasks 扩展在 M5 支持 |
| MCP Apps（M5） | 把界面 DSL 渲染成对话中的表单和卡片 |

### 8.6 工具体验

- 渐进式披露：通过 `catalog_search`、`catalog_describe` 按需加载，避免一次暴露几百个工具；字段的详细说明也在需要时才获取；
- 返回精简：字段可选，单次最多 200 行，游标分页；
- 错误信息面向模型：例如 "无权访问字段 salary"、"stage 只能取以下值……"，附带修正提示；
- 写操作安全：确认页展示冻结的参数和预览（例如 "将修改 37 条记录"）、幂等键、软删除与回收站、字段级变更历史、乐观锁。

---

## 9. 权限体系

详见规格第 8 章。

### 9.1 权限层级

| 层级 | 示例 | 实现方式 |
|---|---|---|
| OAuth scope | 某个 Agent 只被授权读 CRM | `app:crm:read` / `write` / `admin`、`platform:read` / `write` / `admin`；最终权限 = scope 与用户角色的交集 |
| 工具级 | 销售角色看不到 `opportunity_delete` 工具 | 列出工具时按用户角色过滤 |
| 对象级（功能权限） | 能读合同，不能修改 | `Role` 中的权限条目 |
| 行级 | 只看自己及下属负责的客户 | 数据范围编译成 SQL 条件，PG RLS 兜底 |
| 字段级 | 手机号不返回，金额只读 | 投影裁剪 + 写入时校验 |
| 动作条件 | 折扣超过 20% 的商机只有销售经理能赢单 | 权限条目上的 CEL `when` 条件 |
| 附件 | 跟随关联记录和字段 | 取下载令牌时校验 |
| 数据量 | 单次最多返回 200 行；导出、批量有额度 | 调用管道限流与额度 |

### 9.2 实现

- **不引入 OPA 等第二种规则语言**：行级条件使用 DSL 中已有的 CEL，限定为可以翻译成 SQL 的子集，由平台自研的翻译器编译成 SQL 条件（ADR-007）；
- **关系权限在 PG 中实现**：汇报关系、部门层级用闭包表；手动共享（给用户、用户组、部门，可设到期时间）存在共享表中，不依赖单独部署的 OpenFGA；
- **数据库兜底**：每个请求在事务中 `SET LOCAL ROLE` 到应用的读写角色，并设置当前用户、角色、部门等会话变量，配合 PG RLS；
- **只读 SQL 工具（P2）**：只能读取 BI 视图，在只读事务中执行，有超时和行数限制。

---

## 10. 身份认证与 OAuth

详见规格第 9 章。

- **内置 OAuth 2.1 授权服务器**（基于 zitadel/oidc 库，平台补齐 MCP 需要的部分），不依赖单独部署的 Keycloak；
- 遵循 MCP 授权规范：Protected Resource Metadata（RFC 9728）、所有客户端强制 PKCE（S256）、`resource` 参数（RFC 8707）把令牌绑定到具体端点、Client ID Metadata Document；动态客户端注册已被 MCP 弃用，只作为兼容选项（默认关闭）；
- **浏览器不持有令牌**：平台前端使用服务端会话（HttpOnly Cookie），OAuth 令牌只发给 MCP 客户端和服务账号；
- **对接企业 IdP**：本地账号、OIDC（含企业微信、钉钉、飞书的 OIDC 方式）先做；LDAP/AD 随后；SAML 远期；
- **组织架构同步**：部门、人员从企业微信、钉钉、LDAP 等定期同步到平台库（P1）；
- **身份透传**：Agent 始终代表真实用户，禁止共享超级账号；
- **Scope 与端点对应**：例如 `app:crm:read`、`app:crm:write`、`platform:admin`；scope 不足时提示客户端追加授权；
- **服务账号**：系统集成使用 OAuth 客户端凭据（`client_credentials`）对应的服务账号，单独授权并完整审计；平台内部的自动化流程以内置的 `system` 身份或触发者身份运行，并且只能调用本应用的能力。

---

## 11. 业务逻辑层

### 11.1 六种原语，三个机制

| 原语 | 例子 | 机制 |
|---|---|---|
| ① 校验规则 | 折扣超过 30% 必须填理由 | A 写入管道 |
| ② 计算字段 | 合同金额 = Σ 明细 | A 写入管道 |
| ③ 状态机 | 商机阶段流转与守卫 | A 写入管道 |
| ④ 自动化 | 赢单后创建合同并通知财务 | B 流程引擎（Open Workflow） |
| ⑤ 审批 | 会签、或签、条件分支、驳回、超时 | B 审批引擎（`Approval`，平台自定义，与流程通过事件对接） |
| ⑥ 脚本动作 | 复杂定价、调用外部系统 | `Action` 运行 `Script`（goja 沙箱）；流程中调用脚本为 P1 |

所有条件和计算统一使用机制 C：**CEL 表达式引擎**（非图灵完备、静态类型检查、执行成本可限制、前端用 cel-js 执行同一套规则做即时反馈，后端结果为准）。

### 11.2 写入管道

所有写操作（新建、修改、删除、恢复、转移负责人、流转、自定义动作、批量操作）走同一条管道，每次调用一个数据库事务，主要顺序是：

1. 幂等检查
2. 权限检查：功能权限 → 行范围 → 动作条件 → 乐观锁 → 字段权限
3. 审批锁检查（记录在审批中时不可修改）
4. 合并新值；状态机守卫与必填字段
5. 重算公式，执行校验规则
6. 写入数据，维护关联与附件、重算汇总、写变更历史
7. 同一事务内写入 outbox 事件和审计；需要审批的流转在此创建审批实例，而不是直接改状态
8. 事务提交后异步执行：自动化、流程推进、Webhook、通知、索引

完整的 19 步见规格第 7.5 节。

### 11.3 覆盖边界

| 场景 | 实现方式 |
|---|---|
| 校验、联动、计算、汇总 | 表达式 |
| 状态流转 | 状态机 |
| 通知、自动建单、定时提醒 | 自动化（Open Workflow） |
| 多级审批 | 审批（`Approval`） |
| 调用外部系统 | HTTP 连接器（P1）；流程中调用第三方 MCP（远期） |
| 复杂算法 | 脚本（goja 沙箱，只能通过能力访问数据，仍走权限与规则管道） |

### 11.4 风险控制

- 自动化循环触发：同一事件触发的流程链深度上限 5 层，超过后不再触发并告警
- 流程版本：进行中的实例绑定启动时的 DSL 版本
- 可调试性：每次执行保留完整执行轨迹（流程步骤记录）

---

## 12. 界面渲染

详见规格第 12 章。

### 12.1 原则

- **默认生成 + 按需覆盖**：定义对象后自动生成列表、表单、详情；DSL 只描述与默认不同的部分。
- **按钮就是能力**：点击 "赢单" 与 Agent 调用 `opportunity_win` 走同一个能力。
- **权限自动反映到界面**：无权限的字段不显示，无权限的动作不出现按钮；后端仍然完整校验。
- **一份描述，多端渲染**：PC 先行，移动端 H5（P1）、MCP Apps 对话内 UI（M5）复用同一套渲染器。

### 12.2 视图类型

首版：列表、表单、详情、看板、日历、审批中心。随后：仪表盘、用户保存的视图、移动端 H5。远期：甘特、自定义组件。

### 12.3 渲染器

自研，基于 Ant Design 6；表单采用 JSON Forms 标准，配一套自研的 antd 6 渲染器；表格用 TanStack Table，图表用 ECharts。可以参考 amis 的设计思路。渲染器是产品核心资产，界面的 DSL 结构由平台定义，不依赖第三方低代码产品的 schema 设计。

### 12.4 扩展

MVP 不支持自定义组件，界面全部由 DSL 渲染。

---

## 13. AI 能力：说需求即配置

### 13.1 原则

- **平台核心不依赖大模型。** 所有功能都通过 MCP 暴露，客户可以用自己的 Claude、Cursor 或内部 Agent 连接平台（调用 `dsl_*`、`migration_*` 能力修改应用）；无大模型的内网环境也能完整运行。
- **内置 AI 配置助手为可选模块**（P1，M4），支持 OpenAI 兼容接口（内网部署的 Qwen、DeepSeek、vLLM、各类网关）和 Anthropic 接口。助手以当前用户身份、经同一条调用管道调用能力，不拥有任何额外权限。详见规格第 14 章。

### 13.2 为什么生成 DSL 而不是代码

| | AI 直接写代码 | AI 生成 DSL |
|---|---|---|
| 正确性 | 难以验证 | 静态校验 |
| 安全 | 可能绕过权限 | 只能使用平台原语 |
| 可理解 | 业务人员看不懂 | 可翻译成自然语言和流程图 |
| 回滚 | 需要发版 | 发布旧版本即可 |
| 影响分析 | 很难 | 迁移计划可精确计算 |

### 13.3 流程

1. 理解与澄清：读取当前 DSL，发现歧义时主动提问
2. 生成变更：以资源级补丁的形式输出，保存为草稿
3. 自动校验：结构、类型、引用、状态可达性、规则冲突；失败时交回模型修正
4. 影响分析：生成迁移计划，列出步骤、风险、对存量数据和 BI 视图的影响
5. 模拟运行（P2）：自动生成测试数据，在临时应用中执行规则和流转
6. 人工确认：自然语言说明 + 资源 diff + 迁移计划 + 风险
7. 发布：由用户在界面上点击发布，走正常的确认流程；助手自己不能发布

### 13.4 分级确认

发布 DSL 一律需要用户人工确认（助手和外部 Agent 都不能自动发布）。确认的严格程度按迁移计划的风险决定（规格第 6.15、10.1.2 节）：

| 风险 | 示例 | 发布要求 |
|---|---|---|
| 低 / 中 | 加字段、改界面布局、流程与审批、改名 | 应用管理员在确认页确认 |
| 高 | 删除字段或对象、修改行级权限、有损类型变更 | 确认；涉及的小表在迁移前自动备份，大表要求确认已有外部备份 |
| 严重 | 计划风险为严重的发布 | 确认时还要重新认证 |

所有迁移在执行前都经过只读预检，DDL 先在临时 schema 中预演。漂移修复等运维操作按同样的规则确认。

### 13.5 软逻辑

需要判断力的逻辑（线索分配、风险识别、跟进记录归档）可以交给 Agent 在运行时处理：硬规则划定边界，Agent 在边界内决策，同样受权限和审计约束。

### 13.6 质量保障

建设 "需求 → 正确 DSL" 评测集（初始至少 50 个用例），持续评估生成质量，更换模型或修改提示词时做回归测试。

---

## 14. 第三方 MCP 联邦

不在 MVP 范围内。

---

## 15. 标杆场景：AI 原生 CRM

CRM 最适合作为首个应用：底层就是 "对象 + 关系 + 流程 + 权限"。

| 模块 | 平台支撑 | 额外工作 |
|---|---|---|
| 客户/联系人 | DSL | 无 |
| 线索与公海池 | DSL 为主 | 分配、回收规则 |
| 商机 | 状态机 + 计算字段 | 无 |
| 报价/合同/订单/回款 | DSL | 单据转换 |
| 产品与价格 | DSL | 复杂 CPQ 需要脚本 |
| 审批 | 审批引擎 | 无 |
| 数据权限 | 平台能力 | 无 |
| 报表/仪表盘 | 仪表盘视图 | 报表设计能力 |
| 集成 | 连接器 | 企业微信、钉钉、邮件、ERP |

平台成熟后，核心销售流程靠 DSL 可完成约 70–80%。

**差异化：**

| 传统 CRM | AI 原生 CRM |
|---|---|
| 销售手动填表 | 会议、聊天、邮件由 AI 提取并更新数据，人只确认 |
| 打开系统找报表 | 在 Claude、企业微信、飞书中直接提问 |
| 固定字段和流程 | 用自然语言修改 DSL |
| 系统封闭 | 通过 MCP 开放给企业自己的 Agent |

CRM 以 "应用模板" 形式随平台发布，企业导入后按需修改 DSL。

---

## 16. 能力边界：财务（以 SAP 为参照）

平台不能也不应该完整复刻 SAP 财务。

| 模块 | 适配度 |
|---|---|
| 费用报销、应付、应收、主数据 | 适合，DSL 实现 |
| 预算管理 | 部分适合 |
| 业财集成（业务单据自动生成凭证） | 适合，用过账规则 DSL |
| 总账、多币种 | 需要专门编写的会计内核 |
| 固定资产 | 需要专门模块 |
| 成本控制、合并报表 | 不建议涉及 |
| 税务、发票 | 对接专业服务商 |

会计系统要求凭证不可修改只能红冲、借贷平衡、期间锁定、余额与明细一致、十进制精确计算，这些与 "灵活可配置" 冲突，必须写成代码。建议定位为 "业财一体化前端 + AI 财务助手"，总账对接企业已有的金蝶、用友或 SAP。

---

## 17. 技术选型

精确版本与完整依赖见 `docs/spec/02-tech-baseline.md`。下表只列关键选择。

### 17.1 后端

| 组件 | 选型 | 协议 |
|---|---|---|
| 语言 | Go 1.27，静态链接单二进制（不依赖 cgo），前端资源内嵌 | BSD-3 |
| 数据库 | PostgreSQL 19（最低 19.0，唯一外部依赖；不依赖任何数据库扩展，pgvector 只用于 P2 语义检索） | PostgreSQL License |
| 数据库驱动 | pgx v5 | MIT |
| HTTP | 标准库 `net/http` | BSD-3 |
| MCP | 官方 Go SDK（modelcontextprotocol/go-sdk），协议 2026-07-28，无状态 Streamable HTTP | Apache 2.0 |
| 表达式 | cel-go（`cel.dev/cel-go`） | Apache 2.0 |
| DSL 结构与校验 | JSON Schema 2020-12（santhosh-tekuri/jsonschema + invopop/jsonschema）+ 自研语义校验；YAML 用 goccy/go-yaml | Apache 2.0 / MIT |
| 流程 | Open Workflow 官方 Go SDK 负责解析与校验，执行器自研，状态存在 PG | Apache 2.0 |
| 权限 | 自研：CEL 可翻译子集 → SQL，PG RLS 兜底（不用 OPA、Cedar） | |
| OAuth / OIDC | zitadel/oidc（授权服务器）、coreos/go-oidc（对接上游 IdP） | Apache 2.0 |
| 脚本沙箱 | goja | MIT |
| DDL 迁移 | 自研 | |
| 任务队列、定时器、事件 | 基于 PG 自研 | |
| 检索 | PG 全文检索 + 应用层中文分词（go-ego/gse + jieba 词典） | Apache 2.0 / MIT |
| 附件 | 本地磁盘 / S3（aws-sdk-go-v2） | Apache 2.0 |
| 可观测性 | log/slog、OpenTelemetry、Prometheus | BSD-3 / Apache 2.0 |

### 17.2 前端

| 用途 | 选型 | 协议 |
|---|---|---|
| 框架 | React 19 + TypeScript + Vite（含 React Compiler），纯 SPA，pnpm 工作区 | MIT / Apache 2.0 |
| 组件库 | Ant Design 6；移动端 H5 用 antd-mobile | MIT |
| DSL 渲染器 | 自研 | |
| 动态表单 | JSON Forms + 自研 antd 6 渲染器集合（不用 Formily） | MIT |
| 表格 | TanStack Table + TanStack Virtual | MIT |
| 数据请求 | TanStack Query | MIT |
| 本地状态 | Zustand | MIT |
| 流程/审批设计器 | React Flow（xyflow） | MIT |
| DSL 编辑器 | Monaco Editor + monaco-yaml | MIT |
| 表达式、校验 | cel-js、ajv（与后端同一套规则） | MIT |
| 图表 | ECharts | Apache 2.0 |
| AI 对话 | assistant-ui | MIT |
| 代码检查与格式化 | Biome | MIT / Apache 2.0 |
| 接口类型 | 由能力注册表的 JSON Schema 生成 | |

小程序不在规划范围内（不使用 Taro）。

### 17.3 许可证约束

项目为 MIT 协议，Go 静态链接，所有依赖必须是宽松协议（MIT、BSD、Apache 2.0、ISC、PostgreSQL 等）；MPL-2.0 只允许不修改地使用，且每次引入需登记；GPL、LGPL、AGPL、SSPL、BSL 等一律禁止。

| 避免 | 原因 | 替代 |
|---|---|---|
| GPL / AGPL 库 | 与 MIT 分发冲突 | 宽松协议替代品 |
| Redis（7.4 起非宽松协议）、Kafka、NATS、Temporal | 增加中间件，且部分协议不宽松 | 不使用；队列、事件、定时、锁全部用 PG 实现 |
| HashiCorp Vault | BSL | PG 中信封加密存储 + 部署配置中的主密钥 |
| MinIO 服务端 | AGPL | 不内置；兼容任意 S3 存储 |
| AG Grid 企业版 | 商业许可 | TanStack Table |

CI 中用 go-licenses 扫描后端依赖，用构建脚本读取 pnpm 锁文件检查前端依赖；发布包附带自动生成的第三方声明。

### 17.4 仓库结构

仓库 https://github.com/zeokeel/zeokeel，Go module 为 `github.com/zeokeel/zeokeel`，二进制名 `zeokeel`。主要目录（完整说明见规格第 3.2、3.7、12.2 节）：

```
cmd/zeokeel/            主程序：子命令装配、依赖注入
internal/
  web/ httpapi/ mcpserver/ oauth/ auth/          入口层
  registry/                                      能力注册表与调用管道
  data/ authz/ workflow/ schema/ platform/       领域层（schema 含 DSL 校验与迁移引擎）
  files/ search/ assistant/
  snapshot/ expr/                                基础层（应用快照、CEL）
  store/ crypto/ obs/ config/ contract/ run/ outbound/   设施层
migrations/platform/   平台库结构迁移
dsl/
  schemas/             各 kind 的 JSON Schema
  templates/           内置应用模板（crm/、oa/）
dict/                  jieba 词典
web/
  apps/console/        桌面端：平台管理 + 应用工作台
  apps/mobile/         H5
  packages/            api-client、renderer、jsonforms-antd、cel、flow-designer、dsl-editor、ui、i18n 等
tools/                 架构依赖检查、Schema 生成、许可证检查
test/                  端到端、一致性测试
deploy/                Dockerfile、docker compose 示例、systemd unit、Helm chart
docs/
```

包之间只能自上而下依赖，由 CI 检查。

---

## 18. 部署与运维

详见规格第 15 章。

- **交付物**：一个 Go 二进制（含 systemd unit）或一个容器镜像，加 PostgreSQL 19；单机可用 `docker compose`；Kubernetes 的 Helm chart 在 P1 提供；
- **离线安装**：发布包包含二进制、镜像、前端资源和分词词典，支持完全内网环境，不访问外网；
- **安装**：DBA 用超级用户创建平台的管理角色和数据库，之后执行 `zeokeel init --api-group <企业域名>` → `zeokeel doctor` → `zeokeel serve`；`init`、`upgrade` 和日常运行都不再需要超级用户；
- **配置项**：数据库连接、附件后端（本地/S3）与可选的独立文件域名、主密钥、IdP、可选的大模型接口；
- **高可用**：实例无状态可多实例部署，无需会话粘滞（附件需共享存储或 S3），API 与后台 worker 可以拆到不同实例；PG 使用企业已有的高可用方案；
- **升级**：`zeokeel upgrade`（可先 `--dry-run`）升级平台库和各应用的系统表，再滚动重启；同一大版本内平台库迁移只做加法，允许新旧实例并存；
- **备份**：数据库由企业现有方案负责（推荐 pgBackRest，支持时间点恢复）+ 附件目录备份（S3 开启版本控制）+ 主密钥离线保管；单个应用用 `zeokeel app export` / `import` 导出导入；
- **诊断**：`zeokeel doctor` 检查 PG 版本、角色属性、连接数预算、附件完整性等；

---

## 19. 路线图

先做 MVP：里程碑 M1–M3（第 1–26 周），范围和验收标准以规格第 18 章为准。每个里程碑结束时都是一个可安装、可演示的版本。

```
M1 数据底座              M2 业务可用               M3 流程与 AI 搭建
第 1–8 周                第 9–16 周                第 17–26 周
─────────────────────────────────────────────────────────────────────
DSL 定义对象并发布        写入管道全部步骤           流程引擎、定时任务
建库建表、迁移子集        全部字段类型、状态机        审批与审批中心
查询、聚合               完整数据权限、共享          附件（本地/S3）
注册表 + MCP + HTTP      MCP 写能力、确认页         迁移全部阶段
OAuth（PKCE、CIMD）      OIDC、服务账号             DSL / 迁移进入 MCP
只读列表与详情页          表单与表格视图              看板、日历
DSL YAML 编辑器          内置 CRM 模板              内置 OA 模板
─────────────────────────────────────────────────────────────────────
验收：Claude 通过         验收：CRM 模板可用，        验收：Claude 通过 MCP
OAuth 连接应用，          销售与经理权限隔离，        为 CRM 新增对象和审批
按权限查询数据            删除需用户确认              流，确认后不停机生效
```

MVP 之后的规划根据 MVP 的使用反馈再定。

---

## 20. 风险与应对

| 风险 | 说明 | 应对 |
|---|---|---|
| DDL 迁移出错 | 动态改表可能导致数据丢失 | 稳定字段 ID、风险分级、预检与预演、删除先进回收站、高风险迁移前自动备份小表 |
| 权限漏洞 | 行级权限编译错误会导致越权 | 数据库 RLS 兜底、CEL 与 SQL 一致性测试等大量自动化测试 |
| AI 安全 | 提示词注入导致越权或数据外泄 | 权限在数据层执行、审计完整、高风险操作在平台确认页由本人确认、应用 MCP 接入阶段 |
| 界面表达力上限 | 纯 DSL 渲染难以满足所有界面需求 | 默认生成 + 视图覆盖 |
| 权限性能 | 复杂权限在大数据量下变慢 | 尽早压测 |
| 开源商业化 | MIT 协议下他人可以自由分叉和商用 | 商标保护；靠企业支持、实施服务、行业模板获得收入 |
| 范围失控 | 过早追求通用 | 以 CRM 模板为第一个场景打磨平台 |
