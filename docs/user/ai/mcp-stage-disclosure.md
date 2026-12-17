# MCP 接入阶段与渐进式披露

规格依据：第 10.9 节。

"渐进式" 包含五个层面：Agent 看到的工具逐步展开；按授权逐步扩大；应用逐阶段开放；平台功能分里程碑接入；已有系统逐步接入。

## 1. 应用的 MCP 接入阶段

由应用管理员在 DSL 中设置 `Application.spec.mcp.stage`（第 5.4、10.9.3 节）：

| stage | MCP 可用的能力 | MCP 写操作的确认 |
|---|---|---|
| `off` | 无（端点返回 404） | — |
| `readonly`（新建应用默认） | 只有查询类能力 | — |
| `write_confirm` | 全部 | **所有**写操作和后台任务都需要人工确认 |
| `write` | 全部 | 只有删除、高风险及以上、本身要求确认的能力，以及（默认）审批需要确认 |

推荐的上线节奏：

1. 新应用先保持 `readonly`，让 Agent 只读查询，观察效果。
2. 改为 `write_confirm`：Agent 可以写，但每次写都由用户在确认页确认（内置模板默认如此）。
3. 稳定后改为 `write`。

修改方法：在 "应用管理 → DSL" 中修改 `application.yaml` 的 `spec.mcp.stage` 并发布。这是无 DDL 的普通发布，记入审计。

**客户端策略：** 平台管理员可以限制某个客户端能访问的应用与最高阶段（平台设置 `mcp.client_policy`）。实际阶段 = min(应用阶段, 客户端策略阶段)，顺序 `off < readonly < write_confirm < write`。详见 [管理员手册](../admin.md#54-客户端策略)。

阶段只适用于 MCP 通道；界面和平台内置的 AI 配置助手不受它影响。

## 2. 渐进式披露

一个应用可能有上百个能力，全部列给模型会占用大量上下文。平台把工具分为三层（第 10.9.1 节）：

| 层级 | 在 `tools/list` 中 | 如何使用 |
|---|---|---|
| `core` | 列出 | 直接调用 |
| `extended` | `exposure: full` 时列出；`progressive`（默认）时**不列出** | 先 `catalog_search` 找到，`catalog_describe` 取得完整定义，再 `catalog_invoke` 调用 |
| `hidden` | 不列出，`catalog_search` 也不返回 | 只能在界面使用 |

### 2.1 三个目录工具

| 工具 | 输入 | 输出 |
|---|---|---|
| `catalog_search` | `{query, limit?}`（limit 1–20，默认 10） | `{"tools": [{name, title, summary, kind, risk}]}`，按中文分词相关性排序，只返回当前用户有权调用的能力 |
| `catalog_describe` | `{names}`（1–10 个） | `{"tools": [{name, title, description, inputSchema, outputSchema, annotations, kind, risk, confirm, details}], "notFound"?: [...]}` |
| `catalog_invoke` | `{name, arguments}` | 与直接调用该能力相同 |

注意：

- 经 `catalog_invoke` 调用时，scope 不足**不会**触发客户端自动追加授权，而是返回 `insufficient_scope` 错误并说明需要的 scope。
- 客户端对 `catalog_invoke` 的 "始终允许" 相当于允许整个目录。平台的确认闸门按**被调用能力自身**的风险判定，是可靠的防线。

### 2.2 默认分层

| 能力 | 默认层级 |
|---|---|
| 对象的 `query`、`get`、`aggregate` | `core` |
| 对象的 `create`、`update`、流转、对象级动作 | 跟随对象的 `mcp.tier`（默认 `extended`） |
| 对象的 `assign`、`delete`、`restore`、`history`、共享、批量、导入导出 | `extended` |
| 审批（列表、详情、决定、撤回）、附件、任务、`catalog_*` | `core` |
| DSL、迁移、角色、回收站、流程、评论、应用级动作（默认） | `extended` |
| 密钥、个人保存的视图、AI 助手对话 | `hidden`（只在界面） |
| 平台端点：`user_me`、`org_search`、`notification_list`、`app_list`、`confirmation_get`、`catalog_*` | `core`；其余 `extended` |

（第 10.4、10.9.1 节）

### 2.3 应用管理员可以调整

| 需求 | DSL 写法 |
|---|---|
| 某对象常用，希望写工具直接列出 | 对象 `spec.mcp.tier: core` |
| 某对象只在界面使用，不给 Agent | 对象 `spec.mcp.tier: hidden`（发布时记入审计） |
| 某对象的某些能力完全不要（界面也没有） | 对象 `spec.capabilities.disabled: [...]` |
| 应用级动作直接列出 | 动作 `spec.mcp.tier: core` |
| 全部列出，不用目录工具 | 应用 `spec.mcp.exposure: full` |
| 改进模型对工具的理解 | 对象 `spec.mcp.descriptions`；资源与字段的 `description`、`examples` |

每个端点 `core` 层的工具数应当 ≤ 30，超过时 DSL 校验给出警告。

### 2.4 工具列表与权限

- 工具列表按**用户角色**裁剪：用户没有任何权限执行的能力不列出。
- **不按 scope 裁剪**：只读授权时写工具照常列出，调用时再提示追加授权。
- 工具描述只写 "做什么、什么时候用"；字段的详细说明通过 `catalog_describe` 获取，M4 起另外提供资源 `app://<app>/schema/<object>`（第 10.9.2 节）。

## 3. 平台功能分里程碑接入

| 里程碑 | 新增的 MCP 能力 |
|---|---|
| M1 | 应用端点：query、get、aggregate、`catalog_*`、`ui.manifest`；平台端点：`user_me`、`app_list`、`catalog_*` |
| M2 | create、update、assign、流转、delete、restore、share；确认页与 `confirmation_get`；幂等 |
| M3 | 审批、附件、任务、DSL、迁移、角色、回收站列表与清理（Agent 可以 "搭系统"）；平台管理能力 |
| M4 | 批量、导入导出、全文检索、评论；MCP resources、prompts、`subscriptions/listen` |
| M5 | MCP Apps（对话内表单与卡片）；Tasks 扩展 |
| P2 | 聚合端点 `/mcp`、联邦第三方 MCP、接入已有数据库 |

（第 10.9.5 节）

## 4. 已有系统的渐进式接入（P2）

已有业务库可以分三步接入：只读接入（平台读取表结构生成对象草稿，发布后只读查询）→ 影子同步 → 迁入（第 10.9.6 节）。该功能尚未提供。
