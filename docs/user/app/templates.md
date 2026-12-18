# 模板使用

规格依据：第 6.19.1 节、第 18 章；模板源码在 `dsl/templates/`。

## 1. 内置模板

| 模板 | 内容 |
|---|---|
| `crm` | 客户、联系人、商机、商机明细、跟进记录；角色 `sales`（本人 + 公海）、`sales_manager`（本人 + 下属 + 本部门）、`sales_director`（只读全部）；大额商机审批、赢单通知、跟进提醒；客户公海视图、商机看板、跟进日历 |
| `oa` | 请假、报销、用印申请；角色 `employee`、`manager`、`hr`、`finance`、`legal`、`seal_admin`；审批流、审批结果通知、看板与日历视图 |

两个模板的 MCP 接入阶段都是 `write_confirm`（Agent 的所有写操作都需要用户确认）。

## 2. 从模板新建应用

1. 平台管理员打开 "平台管理 → 应用"，选择 "新建"。
2. 填写应用 key（`^[a-z][a-z0-9]{1,23}$`，创建后不可修改）和名称，选择模板。
3. 确认后平台在后台完成：创建数据库角色与 schema → 以模板 DSL 生成草稿 → 迁移并发布 → 启用（第 6.19.1 节）。创建者自动成为应用管理员。

也可以由 Agent 调用 `platform.app.create`（参数 `template` 为模板名）完成。

**改写规则：** 新应用的 key 可以与模板名不同。平台自动改写：组名（改为 `zeokeel.com`）、`Application.metadata.name`、流程的 `document.namespace`、流程中调用的本应用能力 ID 前缀、流程中以 `<旧 key>/` 开头的字符串（事件 `subject`、通知的 `toRole`）。CEL 表达式和标题、说明等自由文本**不改写**（第 6.19.1 节第 6 步）。

## 3. 新建后要做的事

1. **绑定角色成员**："应用管理 → 角色"，把部门、用户组或用户绑定到模板中的角色。模板 `Role` 中的 `members` 只在新建时写入。
2. **检查组织数据**：模板依赖汇报关系和部门负责人，例如 OA 请假审批的 `managerOf`（直属上级）、`departmentLeaderOf`（部门负责人）。审批人解析为空时审批会挂起。
3. **调整 DSL**：在 "应用管理 → DSL" 中按需修改字段、规则、视图，然后发布（见 [发布与迁移](publish-migration.md)）。
4. **调整 MCP 阶段**：试运行稳定后，可以把 `mcp.stage` 从 `write_confirm` 改为 `write`（见 [MCP 接入阶段](../ai/mcp-stage-disclosure.md)）。

## 4. 把模板当作学习材料

模板覆盖了大部分 DSL 写法，适合对照阅读：

| 想学的写法 | 看这里 |
|---|---|
| 自动编号、跨字段校验、病假附件条件必填 | `oa/objects/leave_request.yaml` |
| 带审批的流转、守卫与流转参数 | `oa/objects/leave_request.yaml` 的 `stateMachine` |
| 多步审批、条件步骤、上级 / 部门负责人 / 角色审批人 | `oa/approvals/leave_approval.yaml` |
| 事件触发的通知流程 | `oa/workflows/notify_leave_approved.yaml` |
| 定时流程、`for` 循环 | `crm/workflows/remind_followups.yaml` |
| 公海、字段只读、带条件的流转授权 | `crm/roles/sales.yaml` |
| 只能修改草稿（`when`） | `oa/roles/employee.yaml` |
| 表单显隐规则 | `oa/forms/leave_request_default.yaml` |
| 列表、看板、日历、详情视图 | `crm/views/`、`oa/views/` |

本地校验修改后的模板目录：`zeokeel dsl validate dsl/templates/crm`。
