# 08 权限模型

## 8.1 层次

| 层 | 判定内容 | 在哪里执行 |
|---|---|---|
| 1. OAuth scope | 这个客户端能不能访问这个端点、读还是写 | registry 第 ③ 步（MCP 另在 HTTP 中间件中先检查一次，第 10.5 节） |
| 2. 平台角色 | 平台管理员、审计员 | registry 第 ⑤ 步 |
| 3. 能力暴露 | 能力是否对当前用户可见 | `tools/list`、`/api/capabilities`（按用户角色裁剪，不按 scope 裁剪，第 10.9.1 节） |
| 4. 功能权限 | 能否对某对象执行某动作 | registry 第 ⑤ 步（是否存在授予该动作的条目）+ 写入管道第 3 步（针对具体记录） |
| 5. 行级权限 | 能看见、能操作哪些记录 | 查询编译器注入谓词；写入管道第 2、3 步；数据库 RLS 兜底（8.10） |
| 6. 字段权限 | 能读、能写哪些字段 | 查询编译器投影；写入管道第 5 步 |
| 7. 动作条件 | 针对具体记录的 CEL 条件（`when`） | 写入管道第 3 步 |
| 8. 额度 | 调用频率；导出行数、批量条数 | 调用频率：registry 第 ⑥ 步；导出与批量额度：在 handler 中预扣（registry 第 ⑧ 步） |

写入管道的步骤编号见第 7.5 节，registry 的步骤编号见第 10.5 节。

## 8.2 OAuth scope

| scope | 含义 |
|---|---|
| `platform:read` | 平台端点中 `Kind = query` 的能力 |
| `platform:write` | 平台端点上的**自助类** mutation：`platform.notification.mark_read` / `mark_all_read` / `preferences.set`、`platform.todo.dismiss`、`platform.consent.revoke`、`platform.job.cancel` / `retry`（仅本人创建的任务）、`platform.delegate.set` / `revoke` / `apply`（本人的审批委托）、`platform.token.revoke`（本人的访问令牌，ADR-080）、`platform.ui.preferences.set`（仅界面）、`platform.ui.background.set`（仅界面；本人的背景图，全站背景图另需 `platform_admin`，ADR-437）、`platform.agent.task.cancel` / `resume` / `answer`（本人的任务卡）；包含 `read`。不包含任何管理类能力 |
| `platform:admin` | 平台端点的全部能力（还需要第 8.11 节的角色要求）；包含 `write` |
| `app:<key>:read` | 应用端点中 `Kind = query` 的能力（下面 `admin` 行列出的能力除外） |
| `app:<key>:write` | 应用端点的全部能力（下面 `admin` 行列出的能力除外）；包含 `read` |
| `app:<key>:admin` | `<app>.dsl.*`、`<app>.migration.*`、`<app>.role.*`、`<app>.trash.*`、`<app>.testenv.*`（v2）、`<app>.bi.credentials.reset`、`<app>.sql.query`（P2）、`<app>.flow.cancel`、`<app>.approval.reassign`（还需要应用管理员角色）；包含 `write`。`<app>.secret.*` 不经 MCP 暴露（第 10.12 节），不属于任何 scope，只能由界面会话调用 |
| `offline_access` | 签发刷新令牌 |

- scope 只限制 "这个客户端被授权做什么"，不赋予权限；最终权限 = scope 与用户角色的交集。
- 测试版 MCP 端点 `/mcp/apps/{app}/test`（v2）使用与正式版相同的 scope 取值；两者是不同的 OAuth 资源（受众不同），授权与令牌互不通用（第 6.20.6 节）。
- `Kind = job` 的能力按 mutation 处理（应用端点需要 `write`；平台端点除 `platform:write` 列出的能力外需要 `platform:admin`）。`catalog_invoke` 按被调用能力判定（第 10.5 节第 ③ 步）。
- 平台前端（`web-console`）的会话视为拥有全部 scope；AI 助手（`web-console:assistant`，第 14 章）同样不受 scope 限制，但只能调用其工具集内的能力。
- 应用端点上的 `confirmation_get`（`platform.confirmation.get`）需要 `app:<key>:read`，且只返回能力 ID 属于该应用（`<key>.` 开头）的确认；平台端点上需要 `platform:read`（第 10.6.3 节）。

## 8.3 角色

| 角色 | 定义位置 | 说明 |
|---|---|---|
| `platform_admin` | 内置 | 平台管理全部能力；**不**自动获得任何应用的数据权限 |
| `auditor` | 内置 | 只读查看平台审计和各应用审计（`platform.audit.query`，8.11） |
| `org_admin`（M5，ADR-096） | 内置 | 分级管理员：绑定时必须选择管理范围（部门，含下级）；只能管理范围内的人员、部门、用户组，只能查看范围内人员的平台审计，只能把范围内更下级部门的分级管理员授予范围内的人（逐级向下）。**不**获得任何应用的数据权限，不能管理平台设置、身份源、应用 |
| `app_creator`（v2） | 内置 | 应用构建者：可以新建应用（`platform.app.create`）、浏览模板库，并成为所建应用的应用 `admin`；可以丢弃自己创建的构建中应用（`platform.app.discard`，第 6.20.8 节）。**不**获得其他应用的任何权限，不能停用、删除、导入应用 |
| 应用负责人（`admin`） | 内置，每个应用一个，ID 为保留常量 `rol_admin` | 该应用的全部权限：结构（DSL、迁移、发布、测试版）、全部成员管理、全部数据（`rows: all`，无字段限制，全部动作），不受流转 `roles` 限制。ID 与语义沿用 v1 的 "应用管理员"，界面统一称 "应用负责人"（ADR-227） |
| 应用开发者（`developer`） | 内置，ID 为保留常量 `rol_developer`（ADR-227） | 修改应用结构、发布、管理测试版；**不**获得正式版业务数据（正式版数据按其业务角色），**不**管理正式版成员 |
| 业务管理员（`biz_admin`） | 内置，ID 为保留常量 `rol_biz_admin`（ADR-227） | 管理业务角色的成员、查看全部数据（只读）、处理流程与运维（指定审批人、取消流程、BI 凭据）；**不能**修改应用结构 |
| 业务角色 | DSL `Role` | 应用自定义的角色（如 "资产管理员"、"员工"），权限按第 8.4–8.9 节 |

**名称约定（ADR-237）：** `org_admin` 在规格与界面中统一称 "分级管理员"（不再使用 "部门管理员"）；"部门负责人" 专指部门的 `leader_id`（第 9 章），与分级管理员无关。`app_creator` 统一称 "应用构建者"。

- 平台角色（`platform_admin`、`auditor`、`app_creator`、`org_admin`）的成员存在 `platform.role_binding`（第 4.5.2 节）；`org_admin` 的绑定带 `scope_dept_id`，同一人可有多个范围，管理范围 = 各范围部门的闭包并集。
- **分级管理员的范围规则（ADR-096）：** 人员 "可见" = 其全部部门都在范围内（没有部门的人员不可见）；"可管理" = 可见且不持有平台角色，或只持有范围严格在调用者范围之下的 `org_admin`。新建人员、修改人员部门时所有部门必须在范围内。部门：新建 / 移动的上级必须在范围内；修改、移动、归档的部门必须在范围内且不是范围根。用户组：归属部门（`owner_dept_id`）在范围内、且没有任何平台角色绑定时才可见、可管理；添加的成员必须可管理（不能把自己、平台管理员、审计员或同级、上级分级管理员加入用户组：应用可能把角色绑定给该组，加人等于授予应用角色，ADR-523），移除的成员必须可见。授权：只能授予 / 解除 `org_admin`，主体为可见的用户，范围在调用者范围内且不是范围根。越界一律 `forbidden`（"超出你的管理范围"）。调用者同时是 `platform_admin` 时不受限。
- **测试环境（v2）：** 每个应用的测试环境有自己的 `role_binding`（`app_<key>_test_sys`），用户在测试环境中的有效角色 = 测试环境绑定 ∪ 隐式 `rol_admin`（当且仅当用户在正式版中拥有 `rol_admin`），详见第 6.20.6 节。本章其余规则对测试环境同样适用；角色定义取测试环境运行的草稿中的 `Role`。
- 应用角色成员（`app_<key>_sys.role_binding`）可以是用户、用户组、部门（含下级部门，可选）。
- 用户在一个应用中的有效角色 = 直接绑定 + 所在用户组绑定 + 所在部门绑定的并集。
- **按部门授予的角色（ADR-071）：** DSL 中声明 `scopedByDepartment: true` 的角色，绑定时必须选择适用部门（`scope_dept_id`，可选含下级 `scope_include_children`）。同一成员可在多个部门各绑定一次。用户以该角色访问数据时，`department` 与 `departmentField` 数据范围（8.5）的部门集合改为 "角色部门集合"：用户经各条绑定（直接、用户组、部门）获得该角色时，带部门的绑定给出该部门（含下级时按闭包展开），不带部门的绑定给出用户自己的部门，取并集。角色未声明 `scopedByDepartment` 时忽略绑定上的部门。Subject 中以 `RoleDepts`（角色 ID → 已展开的部门 ID）携带；RLS 中以读取 `role_binding` 的子查询计算（8.10），两者一致。共享（8.9）始终按用户自己的部门。
- **不能移除最后一个应用负责人：** `<app>.role.unbind` 解除 `rol_admin` 绑定后，若该应用中不再有任何人具有 `rol_admin`，拒绝并返回 `conflict`（"解除后应用将不再有任何应用负责人"），事务回滚。"仍有人具有" 指剩余的 `rol_admin` 绑定中至少有一个：用户绑定；有成员的用户组绑定；有直属成员（`include_sub_departments` 时含下级部门成员）的部门绑定。`system` 的隐式 `rol_admin` 不计入。
- 有效角色按用户缓存 60 秒；成员变更时主动失效：同一实例立即失效，其他实例通过 `NOTIFY zeokeel_events, '{"type":"roles_changed","app":"<key>"}'` 失效。用户组成员、部门成员、用户的部门或直属上级、平台角色绑定变化影响全部应用，发送不带 `app` 的 `roles_changed`，接收方清空全部应用的有效角色缓存（第 4.3 节）。
- 删除用户组（`platform.group.delete`）在平台事务中删除其成员关系与平台角色绑定；各应用 `role_binding` 中引用该组的行不在同一事务中删除（平台事务不访问应用 schema），它们因组已无成员而不再授予任何角色；`<app>.role.members` 中这些行的 `displayName` 为空串，应用管理员可用 `<app>.role.unbind` 移除。归档部门同理。
- **至少保留一个平台管理员：** `platform.role.unbind`、`platform.user.disable`、`platform.group.remove_member`、`platform.group.delete` 在提交前检查仍存在至少一个 `status = 'active'`、非服务账号、直接或经用户组拥有 `platform_admin` 的用户；否则返回 `conflict`（"不能移除最后一个平台管理员"），事务回滚。紧急情况下用 `zeokeel user reset-password`（第 15.2 节）恢复。
- **平台本地管理员不能停用（ADR-552）：** 有本地密码（`password_hash` 非空）、非服务账号、直接或经用户组拥有 `platform_admin` 的用户，`platform.user.disable`（确认前校验与执行时）和组织同步停用都返回 `conflict`（"平台本地管理员不能停用"，提示先撤销其平台管理员角色）。组织同步把它记为该人员的同步错误，继续处理其他人员。他们是账号密码登录关闭后外部登录失效时的兜底入口（第 9.1.3 节，ADR-551）。
- **`system` 用户：** `zeokeel init` 创建的内置服务用户（固定 ID `00000000-0000-7000-8000-000000000001`，`is_service = true`，不能登录）。它在每个应用中隐式拥有 `rol_admin`（不写入 `role_binding`），不受第 8.12 节调用频率限制。只在**系统上下文**中使用（8.10）。经 registry 调用时（`ChannelWorkflow`），隐式 `rol_admin` 只在 `Principal.App`（发起调用的流程所属应用）内有效，不能调用其他应用的能力（第 10.5 节第 ⑤ 步、第 11.4.2 节）。

### 8.3.1 应用内置角色与能力矩阵（ADR-227）

每个应用有三个内置角色，另加 DSL 定义的业务角色。用户在应用中的有效角色仍是各绑定的并集（8.3），内置角色与业务角色可以同时持有：例如 "业务管理员 + 资产管理员"——前者管成员、看全部数据，后者决定他能修改哪些记录。

| 能做什么 | 应用负责人 `rol_admin` | 应用开发者 `rol_developer` | 业务管理员 `rol_biz_admin` | 业务角色（DSL） |
|---|---|---|---|---|
| 修改应用结构：`dsl.*`（含 `dsl.adopt` 接管既有表）、`migration.*`、`trash.*`（结构回收站）、`secret.*`、外部连接、入站与 Webhook 设置、`sql.query` | ✓ | ✓ | — | — |
| 测试版：`testenv.*`；在测试版中隐式拥有 `rol_admin`（含角色视角切换 `ZeoKeel-Act-As`、管理测试版成员，第 6.20.6 节） | ✓ | ✓ | — | — |
| 升级导入（`platform.app.import {targetApp}`）、个人令牌的 `app:<key>:admin` scope | ✓ | ✓（令牌 scope 另允许业务管理员） | 令牌 scope ✓ | — |
| 查看角色与成员：`role.list`、`role.members`、`role.explain`、`role.impact` | ✓ | ✓ | ✓ | — |
| 授予 / 解除**业务角色**的成员：`role.bind` / `unbind` | ✓ | — | ✓ | — |
| 授予 / 解除**内置角色**（负责人、开发者、业务管理员）的成员 | ✓ | — | — | — |
| 正式版业务数据 | 全部对象、全部动作、`rows: all`、无字段限制 | 无（按其业务角色） | 全部对象只读：`read`、`export`、`history`、`print`，`rows: all`，无字段限制；写操作按其业务角色 | 按 DSL 条目 |
| 应用级 `Action`（`appActions`） | 全部 | 按业务角色 | 按业务角色 | 按 DSL |
| 流转不受 `roles` 限制（8.7） | ✓ | — | — | — |
| 审批运维：`approval.reassign`、`approval.list_instances {role: all}`、`approval.get`（任意实例） | ✓ | — | ✓ | — |
| 自动化流程：`flow.list` / `get` | ✓ | ✓ | ✓ | — |
| 自动化流程：`flow.cancel` | ✓ | — | ✓ | — |
| `bi.credentials.reset`（BI 视图可读全部数据） | ✓ | — | ✓ | — |
| 删除他人评论（`comment.delete`）、查看 / 取消他人在本应用的后台任务（`job.get` / `cancel`） | ✓ | — | ✓ | — |
| 挂起审批、流程失败等 "需要应用管理者处理" 的通知 | ✓ | — | ✓ | — |
| 控制台入口 | 构建工作室（全部页面） | 构建工作室（不含 "角色与成员" 的授予操作，只读查看） | 应用设置：工作室中只出现 "角色与成员"、"运行记录" | 无 |
| 全局构建入口（模板库、构建者工作台、新建应用向导，12.11） | 不因本角色获得（需 `app_creator` 或 `platform_admin`，ADR-229） | 同左 | 同左 | — |

- **能力级默认值：** 第 8.11 节 "未列出的应用级能力仅应用 `admin` 可调用" 改为 "仅应用负责人可调用"；上表列出的能力按上表。
- **与 DSL 业务角色的关系：** 内置角色不出现在 DSL 中，不能被 DSL 修改，也不能写进 DSL 的 `members`、流转 `roles`、`user.hasRole()`（`hasRole('admin')` 仍表示负责人，`hasRole('developer')` / `hasRole('biz_admin')` 按下文 "保留名" 解析）。业务管理员的 "全部数据只读" 由编译器为每个对象注入一条内置条目（`RoleID = rol_biz_admin`，`Entry = -2`，动作 `read` `export` `history` `print`，`rows: all`），与负责人的内置条目（`Entry = -1`）并列参与第 8.8 节的组合；组成明细同样由父对象派生（ADR-060）。
- **保留名与冲突（ADR-228）：** 内置角色名 `admin`、`developer`、`biz_admin` 是保留名。`admin` 在 DSL 中定义仍是错误（v1 规则）；DSL 定义 `developer` 或 `biz_admin` 是**警告**（`reserved_role_name`："与内置角色重名：按名称引用时指 DSL 角色，内置角色只能按 ID `rol_developer` / `rol_biz_admin` 引用，建议改名"），不阻止发布——这样升级前已有同名业务角色的应用不受影响。冲突时：`role.*` 的 `role` 参数、DSL `members`、流转 `roles`、`hasRole()` 中的名称都解析为 DSL 角色；内置角色只能按稳定 ID 引用；`role.list` 两者都列出（内置角色 `builtin: true`），界面按 ID 操作。
- **DSL 默认业务角色（ADR-231）：** `Role.spec.default: true`（可选，至多一个角色，多个时为错误 `duplicate_default_role`）标记 "新成员通常给这个角色"（例如 "员工"）。只影响界面：角色与成员页默认选中它、添加成员弹窗默认目标为它；不自动给任何人授予。`role.list` 中该角色带 `default: true`。不能标记在内置角色上。
- **"有任一角色" 的能力**（`ui.manifest`、`search`、`catalog.*`、`assistant.*`）：内置角色也算角色，开发者因此能打开正式版站点，但看不到任何对象（没有数据条目）。
- **`hasRole()` 与名称解析：** 没有同名 DSL 角色时，`hasRole('developer')` / `hasRole('biz_admin')` 指内置角色；CEL 的 `user.roles` 为有效角色名（被同名 DSL 角色遮蔽的内置名不出现）。
- **测试版：** 用户在测试环境中的有效角色 = 测试环境绑定 ∪ 隐式 `rol_admin`（当且仅当他在正式版中拥有 `rol_admin` 或 `rol_developer`，第 6.20.6 节）。测试版邀请（`role.bind`，`Env = test`）**不能**选择内置角色（`validation_failed`："测试版的负责人与开发者来自正式版，不能单独邀请"）；为清理旧数据，测试版允许 `unbind` 内置角色。测试版中 "需要应用管理者处理" 的通知（挂起审批、流程失败）发给本环境的 `rol_admin` 绑定者与正式版的负责人、开发者（测试版没有业务管理员）。
- **最后一个负责人：** "不能移除最后一个应用管理员" 改称 "不能移除最后一个应用负责人"，只针对 `rol_admin`；开发者、业务管理员可以为空。负责人人数（`/admin/apps` 的 `ownerCount`、doctor）与 "最后一个负责人" 同口径，不按用户状态过滤。负责人全部离职或长期不在时，由平台管理员 "接管应用"（`platform.app.assign_owner`，ADR-235）。
- **升级迁移：** 既有 `rol_admin` 绑定原样保留，语义不变（负责人拥有原 "应用管理员" 的全部权限），升级后不丢任何权限、不需要数据迁移；新角色从空开始。`zeokeel doctor` 新增检查 `app_owner_hygiene`（警告）：列出负责人超过 3 人、或经用户组 / 部门授予负责人的应用，提示改用开发者 / 业务管理员（第 15 章）。
- **RLS：** 生成的策略不变（首项仍为 `'rol_admin' = ANY (R)`）。业务管理员的全部只读在数据库层通过会话变量表达：有效角色含 `rol_biz_admin` 时，`zeokeel.role_ids` 额外写入全部可读标记 `rol_admin`（8.10）。RLS 只约束 "能触及哪些行"（读行谓词），写权限始终由写入管道按 Subject 判定，因此这个映射与业务管理员 "全部可读、写按业务角色" 的语义一致，既有应用升级后无需重新生成策略。

**角色成员管理能力**（`<app>.role.*`，第 10.4.2 节；可调用者见 8.3.1）。`role` 参数接受角色名（DSL `metadata.name`；内置为 `admin` / `developer` / `biz_admin`，与 DSL 重名时见 8.3.1 "保留名"）或角色稳定 ID；业务管理员调用 `bind` / `unbind` 时目标必须是业务角色，否则 `forbidden`（"只有应用负责人可以调整负责人、开发者与业务管理员"）；成员类型 `subjectType` 为 `user | group | department`，`includeSubDepartments` 只能用于 `department`（否则 `validation_failed`）。bind / unbind 在一个 `zeokeel_app_<key>_rw` 事务中完成幂等占位、写 `role_binding`、`NOTIFY roles_changed`（带应用 key）与应用审计。输出：

| 能力 | 输入 | 输出 |
|---|---|---|
| `role.list` | `{}` | `{roles: [{id, name, title, builtin, memberCount, scopedByDepartment?, default?, level, summary}]}`；内置角色在前，依次为负责人（`title` "应用负责人"）、开发者（"应用开发者"）、业务管理员（"业务管理员"），`builtin: true`；其后按 DSL 顺序；按部门授予的角色 `scopedByDepartment: true`；DSL 默认业务角色 `default: true`；`level` 为 `owner \| developer \| biz_admin \| business`；`summary` 是服务端生成的一句中文能力说明（内置角色为固定文案，业务角色按条目概括，如 "可查看、新建、修改本人负责的资产"） |
| `role.members` | `{role}` | `{role: {id, name, title}, members: [{subjectType, subjectId, displayName, includeSubDepartments, createdBy, createdAt, scopeDepartmentId?, scopeDepartmentName?, scopeIncludeChildren?}]}`；成员已被删除时 `displayName` 为空串；按部门的绑定带适用部门 |
| `role.bind` | `{role, subjectType, subjectId, includeSubDepartments?, scopeDepartment?, scopeIncludeChildren?}` | `{role, roleId, subjectType, subjectId, includeSubDepartments, created, scopeDepartment?, scopeIncludeChildren?}`；同一成员、同一适用部门已绑定时 `created: false`，只更新两个 "含下级" 标志；成员不存在 → `validation_failed`（`subjectId`）；按部门授予的角色缺 `scopeDepartment`、普通角色给出 `scopeDepartment`、部门不存在 → `validation_failed`（`scopeDepartment`） |
| `role.unbind` | `{role, subjectType, subjectId, scopeDepartment?}` | `{role, roleId, subjectType, subjectId, removed, scopeDepartment?}`；`scopeDepartment` 省略时只解除普通绑定；绑定不存在时 `removed: false`（不要求成员仍存在）；最后一个应用负责人见上文 |
| `role.impact`（ADR-230） | 同 `role.bind` 的输入 | `{roleId, level, high, summary, affectedUsers, warnings: [string]}`：授予前的影响说明，query、无副作用。`high` = 目标为内置角色；`summary` 为服务端中文说明（例如 "授予 张三「应用负责人」：他将能修改应用结构、管理全部成员、查看和修改全部数据。"；部门 / 用户组为 "授予 销售部（含下级部门，约 37 人）…"）；`affectedUsers` 为本次授予覆盖的 active 用户数（用户为 1，用户组为成员数，部门按 `includeSubDepartments` 展开）；`warnings` 例如 "按部门授予负责人：将来调入该部门的人也会自动成为负责人"。`role.bind` 的 `DryRun` 返回同一 `summary`（确认卡第一段），因此任何通道上的确认都显示同样的影响说明 |
| `role.explain`（ADR-239） | `{userId}` | `{user: {id, displayName}, roles: [{id, name, title, level, sources: [{type: user \| group \| department \| implicit, id?, name?, includeSubDepartments?, scopeDepartmentName?}]}], test?: [同 roles 的项], canUse: bool, reason?}`（`test` 在测试环境未就绪时省略）：某人在本应用的有效角色与来源（直接授予、经用户组、经部门、测试版中由正式版负责人 / 开发者隐式获得）；没有任何角色时 `canUse: false`，`reason` 为 "他不在本应用的任何角色中"。用于回答 "他为什么能 / 不能用这个应用" |

```sql
CREATE TABLE app_<key>_sys.role_binding (
  role_id       text NOT NULL,          -- Role 的稳定 ID，内置 admin 为 "rol_admin"
  subject_type  text NOT NULL,          -- user | group | department
  subject_id    uuid NOT NULL,
  include_sub_departments boolean NOT NULL DEFAULT false,   -- 仅 subject_type = department 时有意义
  created_by    uuid NOT NULL, created_at timestamptz NOT NULL,
  scope_dept_id uuid,                   -- 按部门授予（ADR-071）：适用部门；NULL 为普通授予
  scope_include_children boolean NOT NULL DEFAULT false     -- 适用部门是否含下级
);
CREATE UNIQUE INDEX ux_role_binding ON app_<key>_sys.role_binding
  (role_id, subject_type, subject_id, (coalesce(scope_dept_id, '00000000-0000-0000-0000-000000000000'::uuid)));
CREATE INDEX ix_role_binding_subject ON app_<key>_sys.role_binding (subject_type, subject_id);
```

## 8.4 权限条目

`Role.spec.permissions` 中的每一项称为一个**权限条目**。条目的字段：

| 字段 | 说明 |
|---|---|
| `objects` | 对象名列表，或 `"*"`（本应用全部对象）。应用级 `Action` 不通过权限条目授予，见下文 `appActions` |
| `actions` | 动作列表：`read` `create` `update` `delete` `restore` `assign` `export` `history` `share`，流转名，自定义动作名，或 `"*"`（全部动作） |
| `rows` | 数据范围列表，见 8.5；省略表示 `[{scope: all}]`；对 `create` 无意义（忽略） |
| `fields.deny` | 不可读也不可写的字段 |
| `fields.readOnly` | 可读不可写的字段 |
| `when` | CEL 条件，见 8.7 |

动作的含义：

| 动作 | 授予的能力（第 10.4.1 节） |
|---|---|
| `read` | `query`、`get`、`aggregate`；也是 `history`、`shares`、附件下载、评论读取的前提 |
| `create` | `create`；`import` 中的新建 |
| `update` | `update`；`bulk_update`；`import` 中的更新 |
| `delete` / `restore` | `delete`、`bulk_delete` / `restore` |
| `assign` | `assign`（修改 `owner_id`：转移负责人；对 `owner_id` 为空的记录执行 assign 给自己即 "公海领取"） |
| `export` | `export`（另需 `read`，导出内容按读规则裁剪） |
| `history` | `history`（另需对该记录可读） |
| `share` | `share`、`unshare`、`shares`（另见 8.9 的限制） |
| 流转名 | 该流转能力、`bulk_transition` |
| 自定义动作名 | 该对象级 `Action` 能力 |

**应用级 `Action`**（`spec.object` 省略的动作，第 5.9.1 节）不属于任何对象，由 `Role.spec.appActions`（动作名列表或 `"*"`，第 5.6 节）授予：用户的任一有效角色的 `appActions` 含该动作名或 `"*"` 即可执行。应用级动作没有记录，因此没有 `rows`、字段限制和 `when`；应用 `admin` 可执行全部应用级动作。

## 8.5 数据范围

| scope | 记录集合（SQL 谓词，`t` 为目标表） |
|---|---|
| `all` | `true` |
| `owner` | `t.owner_id = :user_id` |
| `subordinates` | `t.owner_id IN (SELECT descendant_id FROM platform.user_closure WHERE ancestor_id = :user_id AND depth > 0)` |
| `department` | 负责人属于当前用户**任一部门或其下级部门**：`t.owner_id IN (SELECT ud.user_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id WHERE dc.ancestor_id = ANY(:user_dept_ids))` |
| `created_by_me` | `t.created_by = :user_id` |
| `field` | `t.<user 字段> = :user_id` 或 `:user_id = ANY(t.<multiuser 字段>)`，用 `field: <字段名>` 指定 |
| `company`（M5，ADR-095） | 记录的公司字段（对象 `spec.company.field`）属于用户的公司：`includeSubsidiaries`（默认 `true`）时 `t.<公司字段> IN (SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = ANY(:company_ids))`，否则 `t.<公司字段> = ANY(:company_ids)`。对象未声明 `spec.company` 时校验失败（`objects: "*"` 时该对象上此项为假） |
| `departmentField`（ADR-077） | 记录上的部门字段属于用户部门：`includeChildren: true` 时 `t.<department 字段> IN (SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = ANY(:role_dept_ids))`，否则 `t.<字段> = ANY(:role_dept_ids)`；用 `field: <department 字段>` 指定 |
| `filter` | CEL 可翻译子集（8.6），翻译为 SQL |

- `:user_id`、`:user_dept_ids` 在查询编译器中是绑定参数；在 RLS 策略中替换为会话变量表达式（8.10）。
- `:role_dept_ids`：条目所属角色是按部门授予的角色（8.3）时为该角色的部门集合（查询编译器中为 `Subject.RoleDepts[角色]`，没有按部门绑定时为 `:user_dept_ids`；RLS 中为读取 `app_<key>_sys.role_binding` 的子查询），否则等于 `:user_dept_ids`。`department` 范围同样使用 `:role_dept_ids`。
- `:company_ids`：用户的公司集合（各部门所属公司：部门自身或最近的公司祖先，ADR-095），查询编译器中为 `Subject.CompanyIDs`，RLS 中为子查询（8.10）。只有 `company` 可以写 `includeSubsidiaries`。
- 只有 `departmentField` 可以写 `includeChildren`。按 "负责 / 分管的部门" 授权（设计中的 `of: managed`）未实现：用按部门授予的角色绑定到负责的部门表达（ADR-077）。
- 一个条目的 `rows` 中多项之间为**或**。
- 共享行：被共享者对该对象至少有一个授予 `read` 的条目时，手动共享给他（直接、所在用户组、所在部门，不含下级部门）且 `expires_at` 为空或晚于当前时间的记录可见（8.9）。

## 8.6 CEL 到 SQL 的可翻译子集

本节是 CEL → SQL 可翻译子集的**唯一权威**（第 5.15.2 节的 "可翻译为 SQL" 列引用本节）。以下三处只能使用本节列出的结构：

- **行级条件**：`Role` 条目 `rows` 中的 `filter`；
- **汇总过滤**：`x-zeokeel-rollup.filter`（第 5.5.6 节）；
- **有损类型转换的 `USING` 表达式**（第 6 章）。

| CEL | SQL | 行级条件 | 汇总过滤 | `USING` |
|---|---|---|---|---|
| `self.<字段>` | `t.<列>`（`USING` 中为不带表别名的 `<列>`） | 是 | 否 | 是 |
| `child.<字段>` | 子表的 `<列>` | 否 | 是 | 否 |
| `has(self.<字段>)` / `has(child.<字段>)` | `t.<列> IS NOT NULL`（`child.` 为子表的 `<列>`；`USING` 中为不带表别名的 `<列>`） | 是 | 是 | 是 |
| `!has(self.<字段>)` / `!has(child.<字段>)` | `<列> IS NULL`（表别名规则同上） | 是 | 是 | 是 |
| 字面量（string、int、double、bool、null） | 绑定参数（`USING` 与汇总函数中为带类型转换的 SQL 字面量） | 是 | 是 | 是 |
| `user.id` | `:user_id` | 是 | 否 | 否 |
| `user.departments` | `:user_dept_ids` | 是 | 否 | 否 |
| `==` `!=` `<` `<=` `>` `>=` | 同名运算符（与 `null` 字面量比较见下文） | 是 | 是 | 是 |
| `&&` `\|\|` `!` | `AND` `OR` `NOT` | 是 | 是 | 是 |
| `+` `-` `*` `/`（数值） | 同名运算符；decimal 按 `numeric` 计算 | 是 | 是 | 是 |
| `x in [a, b]` | `x = ANY(ARRAY[…])` | 是 | 是 | 是 |
| `x in self.<multi 字段>` | `x = ANY(t.<列>)` | 是 | 否 | 是 |
| `s.startsWith(p)` / `endsWith` / `contains` | `LIKE`（转义 `%` `_` `\`） | 是 | 是 | 是 |
| `size(self.<text 字段>)` | `char_length(t.<列>)` | 是 | 是（`child.`） | 是 |
| `size(self.<multi 字段>)` | `cardinality(t.<列>)` | 是 | 是（`child.`） | 是 |
| `round(x, n)` | `app_<key>_sys.round_half_even(x, n)`（迁移引擎为每个应用生成的 `IMMUTABLE` 函数，银行家舍入，与 Go 实现一致） | 是 | 是 | 是 |
| `today()` `addDays(t, n)` `daysBetween(a, b)` | 对应的日期表达式，时区取应用设置，不依赖会话 `TimeZone`：`today()` → `(date_trunc('day', now() AT TIME ZONE '<应用时区>') AT TIME ZONE '<应用时区>')`（timestamptz，应用时区当天 00:00）；与 date 列比较时再取 `::date` 的形式 `(now() AT TIME ZONE '<应用时区>')::date` | 是 | 否 | 否 |
| `isSubordinateOf(a, b)` | `platform.user_closure` 子查询 | 是 | 否 | 否 |
| `inDepartment(a, d)` | `platform.user_department` + `platform.department_closure` 子查询 | 是 | 否 | 否 |
| `deptUnder(d, a)`（ADR-077） | `platform.department_closure` 子查询 | 是 | 否 | 否 |

- **空值判断只能用 `has()`：** 值为 NULL 的字段不出现在 `self` / `child` 中（第 5.15.1 节），`self.x == null` 在 CEL 中因字段不存在而求值出错，不能用于判断空值；翻译器遇到与 `null` 字面量的 `==` / `!=` 比较时报校验错误，提示改用 `!has(self.x)` / `has(self.x)`。
- 汇总过滤在系统上下文中执行且结果被存储，因此禁止依赖用户或当前时间的结构（`user.*`、`today()` 等）。
- `USING` 表达式在迁移时对每一行求值一次，同样禁止 `user.*` 和时间函数。
- 不在表中的结构（宏、`matches`、`user.hasRole`、跨对象访问、在不允许的位置使用的结构等）出现在上述三处时，DSL 校验失败。
- **作用于多个对象的行级条件**：`Role` 条目的 `objects` 列出多个对象或为 `"*"` 时，`rows[].filter` 会分别翻译为每个目标对象的 SQL。DSL 校验对每个目标对象分别做类型检查与可翻译检查（`self` 为该对象的字段），任一对象上不通过即校验失败，错误消息指明对象名。可翻译性按字段的**逻辑类型**判断（例如 `ref`、`user`、`department` 与普通 uuid 列、`multiref` 与 `multifile` 的区别），而不只是 CEL 类型。
- 翻译器由 `internal/expr/sqlgen` 实现，对每一种结构都有 Go 求值与 SQL 求值一致性的测试（第 17 章），包括 NULL 语义：CEL 中值为 NULL 的字段不出现在 `self` 中（第 5.15 节），翻译时 `self.x == v` 对 NULL 列为假，与 SQL 三值逻辑在 `WHERE` 中的结果一致。

**翻译形式补充**（`<tz>` 为应用时区的 IANA 名，以字符串字面量内联；`t.` 为表别名，`USING` 与 RLS 中省略）：

- **NULL 与求值错误**：CEL 中求值出错的子表达式（访问 NULL 字段、整数溢出、除以零等）在 SQL 中为 NULL。`WHERE` / RLS 策略中 NULL 视为不满足，`OR` 另一侧为真时整体为真，与 CEL 的错误吸收（`error || true == true`、`error && false == false`）一致。`USING` 中求值出错的行得到 NULL。
- **文本比较**：`<` `<=` `>` `>=` 的左操作数加 `COLLATE "C"`（UTF-8 字节序与 Unicode 码点序一致，与第 5.15.2 节一致，不受数据库排序规则影响）；`==` `!=` 不加。`size(<text>)` 为 `char_length`（码点数）。
- **整数运算**：`+` `-` `*` 与取负在 `numeric` 中计算，再转回 `bigint`，超出 bigint 范围时为 NULL（CEL 中为求值错误；直接用 bigint 运算会让整条语句报错）：`nullif(nullif(least(greatest(<numeric 结果>, -9223372036854775809), 9223372036854775808), 9223372036854775808), -9223372036854775809)::bigint`。整数除法为 `div(a::numeric, nullif(b, 0))`（向零截断，与 CEL 一致），再做同样的范围检查。
- **除以零 → NULL**：整数与 decimal 的 `/` 都把除数写成 `nullif(b, 0)`，除以零得到 NULL。注意 CEL 中 double 除以零得到 ±Inf 而不是错误，这是 Go 求值与 SQL 唯一有意保留的差异；需要时在条件中先判断 `b != 0.0`。另外 SQL 中 decimal 按 `numeric` 精确计算，CEL 中为 double：`self.amount + 0.2 == 0.3` 在 `amount = 0.1` 时 SQL 为真、CEL 为假，条件中不要对计算结果做精确相等比较。
- **`round(x, n)`**：`app_<key>_sys.round_half_even((x)::numeric, n)`；`n` **必须是整数常量**（字面量，可为负），字段或表达式作为 `n` 时校验失败。
- **`today()`**：与 date 列比较时为 `(now() AT TIME ZONE <tz>)::date`；与 timestamptz 比较时为 `(date_trunc('day', now() AT TIME ZONE <tz>) AT TIME ZONE <tz>)`。date 列与 timestamptz 比较时 date 换算为 `(d::timestamp AT TIME ZONE <tz>)`（应用时区当日 00:00）。
- **`addDays(t, n)`**：天数先做范围检查 `N = nullif(nullif(least(greatest(n, -1000001), 1000001), 1000001), -1000001)::int`（超出 ±1000000 为 NULL，与 CEL 求值出错一致）；`t` 为 date 时为 `(t + N)`（date），否则为 `(((t AT TIME ZONE <tz>) + N * interval '1 day') AT TIME ZONE <tz>)`，在应用时区中加日历日并保持当地钟点。
- **`daysBetween(a, b)`**：`((D(b) - D(a)))::bigint`，`D(x)` 对 date 为其本身，对 timestamptz 为 `(x AT TIME ZONE <tz>)::date`（日历日之差）。
- **`isSubordinateOf(a, b)`**：`((a, b) IN (SELECT uc.descendant_id, uc.ancestor_id FROM platform.user_closure uc WHERE uc.depth > 0))`（不含本人）。
- **`inDepartment(u, d)`**：`((u, d) IN (SELECT ud.user_id, dc.ancestor_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id))`（`department_closure` 含 depth 0 的自身行，因此包含本部门与下级部门）。
- **`deptUnder(d, a)`**：`((d, a) IN (SELECT dc.descendant_id, dc.ancestor_id FROM platform.department_closure dc))`（含 depth 0 的自身行：部门本身或其下级部门；不在部门树中的 ID 为假）。
  三个组织函数的参数必须是 uuid：`user` / `department` / `ref` / `file` 字段、`user.id` 或字符串字面量（按 uuid 转换）。
- **字面量类型**：字符串字面量与 uuid / time 列比较或参与 `in` 时按列类型转换；`startsWith` / `endsWith` / `contains` 用于 uuid、time 列时先转为 `text`。模式为字段时在 SQL 中用 `replace` 转义 `\` `%` `_`。`x in []` 翻译为 `false`。
- **不可翻译的字段类型**：`json`、`multiref`、`multifile`（没有可直接比较的列，第 5.5.4 节）。另外字面量上的 `size()`、列表下标 `l[i]`、optional（`self.?x`）、`duration()` / `timestamp()`、类型转换函数（`int()`、`double()`、`string()`）、`%`、字符串拼接、三元运算符都不在子集中。
- 跨对象变量 `ref.*`、`parent`、`children`、`line`（ADR-062）**不可翻译**：出现在行级条件、汇总过滤或 `USING` 中时，DSL 校验与权限编译报错（它们只在服务端内存中求值）。

## 8.7 动作条件（`when`）

- `when` 是在内存中针对具体记录求值的 CEL 条件，可以使用全部 CEL 功能，变量为 `self`、`user`、`input`、`now`。
- 用于：只有满足条件的记录才能执行某个流转或动作，例如 `self.total < 50000.0 || user.hasRole('director')`。
- 求值时机：写入管道第 3 步（第 7.5 节）。`self` 为第 2 步加载的现有记录；对 `create`，`self` 为请求中提供的字段（不含默认值）。求值出错视为不满足。
- 对 `read` 动作设置 `when` 是校验错误（读权限必须能翻译成 SQL）。
- **流转的 `transitions[].roles`（第 5.5.7 节）**：与 `Role` 条目**同时满足**（交集）。即执行流转既要满足 8.8 写规则第 1 条，又要求用户在该应用的有效角色中包含 `roles` 中的任一角色；省略 `roles` 表示不额外限制。应用 `admin` 不受 `roles` 限制。

## 8.8 组合规则（多个角色、多个条目）

设用户在应用中适用于对象 O 的条目集合为 E。应用负责人（`rol_admin`）视为一个 `objects: "*"`、`actions: "*"`、`rows: all`、无字段限制的条目；业务管理员（`rol_biz_admin`）视为一个 `objects: "*"`、`actions: [read, export, history, print]`、`rows: all`、无字段限制的条目（8.3.1）；应用开发者不贡献任何条目。

**读：**

1. 行集合 = ⋃ { rows(e) : e ∈ E 且 e 授予 `read` } ∪ 共享给用户的有效记录（8.5、8.9）。
2. 字段 f 在记录 r 上可读，当且仅当存在 e ∈ E，e 授予 `read`，r ∈ rows(e)，且 f ∉ deny(e)；或 r 是共享给用户的记录且 f 满足 8.9 的字段规则。
3. SQL 实现：
   - 若字段 f 在所有授予 `read` 的条目中都未被 deny，直接投影；
   - 否则投影为 `CASE WHEN (<允许 f 的条目的行谓词之 OR>) THEN t.f END AS f`，并同时投影一个布尔列 `__f_visible`；结果中 `__f_visible = false` 的字段被省略。
4. **过滤、排序、聚合、检索**只能引用在**所有**授予 `read` 的条目中都未被 deny 的字段，否则拒绝（`forbidden`，防止借过滤条件探测值）。适用范围：
   - `filter`、`sort`、keyset 游标涉及的字段；
   - 聚合的 `metrics.field`（含 `min`、`max`、`count_distinct`、`sum`、`avg`）、`groupBy`、`having`（第 7.4 节）；
   - 全文检索参与匹配的字段（第 13.2.3 节）。
5. **跨对象引用**（过滤 `customer.level`、`expand`）：要求用户对目标对象有授予 `read` 的条目；目标字段对目标对象满足第 4 条；目标记录套用目标对象的行级谓词（不可见的目标记录视为不匹配 / 不展开）（第 7.2.1 节）。

**写（update / delete / restore / assign / 流转 / 动作）：**

1. 记录 r 可执行动作 a，当且仅当存在 e ∈ E，e 授予 a，r ∈ rows(e)，并且 e 的 `when`（如有）对 r 为真；或 a = update 且 r 上存在对用户有效的 `edit` 级共享（8.9）。流转另需满足 8.7 的 `roles`。
2. 实现：第 2 步按**读**行谓词 `SELECT … FOR UPDATE`（不可见 → 404）；同一条 SELECT 中为每个授予 a 的条目投影一个布尔列 `rows(e)`，第 3 步据此与 `when` 判定。不满足第 1 条时：记录可读返回 `forbidden`（403），不可读返回 `not_found`（404）。
3. update 时字段 f 可写，当且仅当存在满足第 1 条的 e，且 f ∉ deny(e) ∪ readOnly(e)；通过 `edit` 共享获得的 update 按 8.9 的字段规则。
4. create：存在授予 `create` 的条目（且其 `when` 为真）即可；可写字段 = ⋃ (全部字段 − deny(e) − readOnly(e))，e 取授予 `create` 的条目。

**组成明细（主从单据，ADR-060）：** 父对象 `spec.relations.<名>.composition: true` 的明细对象不独立授权：

- 编译时，明细的条目由父对象的条目派生：父的每个条目（含内置 admin）派生一个明细条目，`rows` 为空、`when` 为空；角色在明细对象上的条目只保留字段部分（`fields.deny` / `fields.readOnly`，同一角色多个条目取并集），写 `rows` 是编译错误（`objects: "*"` 通配条目中的 `rows` 对明细忽略）。明细的父对象本身不能是明细（最多两层）。
- 动作映射：明细上的 `create` / `update` / `delete` / `restore` 映射为父对象的 `update`；其余动作（`read`、`history`、`export` 等）取父对象的同名动作。能力级授权（第 10.5 节第 ⑤ 步）同样按映射判定。
- 读行谓词：明细条目的 rows(e) = `EXISTS (SELECT 1 FROM <父表> t_p WHERE t_p.id = t.<fk> AND t_p.deleted_at IS NULL AND (<父条目的 rows(e)，表别名 t_p> OR <父对象的共享谓词>))`；父表别名为 `<明细别名>_p`，参数编号顺延。父条目 rows 为 `all` 时括号内为 `true`。写动作的 rows(e) 同形，但不或上共享谓词。明细记录不单独共享（共享父记录即可）。
- 写入管道的判定见第 7.5.1 节：组成写由父记录的 create / update 判定，明细只应用字段限制；独立写明细先锁定父记录并要求父的 `update`（含 `when`）、审批锁与 `editableWhen`。
- 明细表的 RLS（8.10）见下文。

**单据转换（Conversion，ADR-066）：** 能力 `<app>.<from>.<转换名>` 需要源对象上授予 `<转换名>` 动作的条目（与对象级 Action 相同，按源记录判定 rows(e) 与 when），且对目标对象有授予 `create` 的条目（when 对目标表头的初值求值）。界面按同一规则决定是否显示转换按钮。

**应用级 `Action`：** 不参与上述读写规则，只按第 8.4 节的 `appActions` 判定（存在有效角色的 `appActions` 含该动作名或 `"*"`）；没有行范围、字段限制和 `when`。

**字段权限之外，以下字段永远不可写：** 系统列（`owner_id` 只能通过 `assign` 修改）、公式、汇总、自动编号、状态机字段（只能通过流转修改）。

## 8.9 手动共享

```sql
CREATE TABLE app_<key>_sys.record_share (
  object_id     text NOT NULL,
  record_id     uuid NOT NULL,
  subject_type  text NOT NULL,      -- user | group | department
  subject_id    uuid NOT NULL,
  level         text NOT NULL,      -- read | edit
  shared_by     uuid NOT NULL,
  expires_at    timestamptz,
  created_at    timestamptz NOT NULL,
  PRIMARY KEY (object_id, record_id, subject_type, subject_id)
);
CREATE INDEX ix_record_share_subject ON app_<key>_sys.record_share (subject_type, subject_id, object_id);
```

- 发起共享和取消共享（`<app>.<object>.share`、`unshare`）必须同时满足：存在授予 `share` 的条目 e 且 r ∈ rows(e)；并且用户**通过角色条目（而非共享）**对 r 有 `update` 权限（8.8 写规则第 1 条，不计 `edit` 共享）。因此被共享者不能再次共享。`shares`（查看某记录的共享列表）要求同样的权限。
- 被共享者必须对该对象有任一授予 `read` 的条目；否则共享不生效（创建时界面提示，记录仍保存）。
- `department` 共享只对该部门的直属成员（`platform.user_department`）生效，**不含**下级部门。
- `expires_at` 在查询编译器和 RLS 中都生效：过期的共享等同于不存在；过期行由每天的清理任务删除。
- 共享记录上的字段可读性：采用被共享者所有授予 `read` 的条目中**最宽**的字段集合（deny 的交集）。
- `edit` 级共享：允许 update，可写字段 = ⋃ (全部字段 − deny(e) − readOnly(e))，e 取被共享者所有授予 `read` 的条目；不授予 delete、restore、assign、share、流转和自定义动作。
- 查询编译器中共享部分的谓词：

```sql
EXISTS (
  SELECT 1 FROM app_<key>_sys.record_share s
   WHERE s.object_id = '<对象稳定 ID>' AND s.record_id = t.id
     AND (s.expires_at IS NULL OR s.expires_at > now())
     AND (   (s.subject_type = 'user'       AND s.subject_id = :user_id)
          OR (s.subject_type = 'group'      AND s.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = :user_id))
          OR (s.subject_type = 'department' AND s.subject_id = ANY(:user_dept_ids))))
```

该谓词只对 "至少有一个授予 `read` 的条目" 的用户加入行集合（编译时判定，不在 SQL 中判定）。RLS 策略中同一条件改为运行时判定：共享项包在 `R && ARRAY[<在该对象有授予 read 的条目的角色 ID>]::text[]` 之下（8.10），因此在该对象没有 `read` 条目的用户在两处都看不到共享给他的记录；除 `rol_admin` 外没有角色授予 `read` 时，策略中不生成共享项。

## 8.10 数据库层兜底（RLS）

- 每张业务表启用并强制 RLS，一条策略 `rls_<对象短码>`，`FOR ALL TO zeokeel_app_<key>_rw`。表属主 `zeokeel_app_<key>_owner` 与 `zeokeel_app_<key>_migrator` 均具有 `BYPASSRLS`，不受策略约束（属主需要它：迁移 DDL 中外键的添加与 `VALIDATE` 以属主身份扫描数据，第 4.2.2 节）；`FORCE` 保证将来任何不具 BYPASSRLS 的属主仍受约束。
- 策略谓词由迁移引擎根据 `Role` 生成，与查询编译器使用同一套翻译（8.6），只是参数改为读取会话变量（会话变量由写入管道和查询管道在每个事务开始时设置，第 4.2.3 节）：

| 编译器参数 | RLS 中的表达式（下文记为 U、R、D） |
|---|---|
| `:user_id` | U = `nullif(current_setting('zeokeel.user_id', true), '')::uuid` |
| 有效角色 | R = `coalesce(nullif(current_setting('zeokeel.role_ids', true), ''), '{}')::text[]`；有效角色含 `rol_biz_admin` 时，写入会话变量的集合额外含全部可读标记 `rol_admin`（8.3.1，ADR-240）；`rol_developer` 不影响 R |
| `:user_dept_ids` | D = `coalesce(nullif(current_setting('zeokeel.dept_ids', true), ''), '{}')::uuid[]` |
| `:role_dept_ids`（按部门授予的角色 X，ADR-071） | `ARRAY(SELECT dc.descendant_id FROM app_<key>_sys.role_binding rb JOIN platform.department_closure dc ON dc.ancestor_id = rb.scope_dept_id AND (rb.scope_include_children OR dc.depth = 0) WHERE rb.role_id = 'X' AND <rb 对 U 生效> UNION SELECT unnest(D) WHERE EXISTS (<X 的不带部门且对 U 生效的绑定>))`；"对 U 生效" 与有效角色的计算相同（直接、用户组、部门含下级） |
| `:company_ids`（ADR-095） | `ARRAY(SELECT DISTINCT ON (ud.dept_id) dc.ancestor_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id JOIN platform.department d ON d.id = dc.ancestor_id AND d.is_company WHERE ud.user_id = U ORDER BY ud.dept_id, dc.depth)`（不新增会话变量；`_rw` 有 `platform.department (id, is_company)` 的列级 `SELECT`） |

- **组成明细**（ADR-060）的策略不复制父谓词：`USING (EXISTS (SELECT 1 FROM <父表> p WHERE p.id = <fk>) OR (updated_by = U AND updated_at = transaction_timestamp()))`。子查询以同一角色执行，父表的 RLS 在其中自动生效，因此父记录对当前会话可见时明细可见；父的行级规则变化时明细策略不必改。
- `current_setting(…, true)` 在变量未设置时返回 NULL，事务级 `set_config` 结束后变量在该连接上变为空字符串；`nullif` / `coalesce` 把两种情况都变成 NULL 或空数组，策略结果为假（拒绝），不会报错。
- 结构（示例对象 `opportunity`，短码 `t9q2w7e4r5`）：

```sql
ALTER TABLE app_crm.opportunity ENABLE ROW LEVEL SECURITY;
ALTER TABLE app_crm.opportunity FORCE ROW LEVEL SECURITY;

CREATE POLICY rls_t9q2w7e4r5 ON app_crm.opportunity
  AS PERMISSIVE FOR ALL TO zeokeel_app_crm_rw
  USING (
        'rol_admin' = ANY (R)
     OR ('rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R6' = ANY (R) AND (<该角色授予 read 的条目的行谓词之 OR>))
     OR …
     OR (R && ARRAY['rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R6', …]::text[]   -- 在该对象有授予 read 的条目的角色（不含 rol_admin）
         AND <共享谓词，8.9，:user_id → U，:user_dept_ids → D>)
     OR (updated_by = U AND updated_at = transaction_timestamp())
  )
  WITH CHECK (true);
```

  上面的 U、R、D 在生成的 DDL 中展开为完整表达式；行谓词中的表别名 `t.` 在策略中去掉（直接引用本表列）。
- 共享项必须带角色前提（与查询编译器 "只对有 `read` 条目的用户加入共享谓词" 一致，8.9）：只有有效角色中至少一个在该对象上有授予 `read` 的条目时，共享给他的记录才可见。
- `USING` 使用**读**行谓词：它约束 `SELECT`、`SELECT … FOR UPDATE`、`UPDATE`、`DELETE` 能触及的行。更细的写权限（8.8 写规则）由写入管道判定。
- 最后一项 "本事务中由当前用户写入的行" 用于 `INSERT … RETURNING` 和 `UPDATE … RETURNING old.*, new.*`：PG 对带 `RETURNING` 的写入会用 `USING` 检查新行，转移负责人（`assign`）或新建不在本人读范围内的记录时，新行必须仍可返回。写入管道在 INSERT 和 UPDATE 时总是设置 `updated_by = 当前用户`、`updated_at = now()`（即 `transaction_timestamp()`）。
- `WITH CHECK (true)`：新行的值由写入管道校验，RLS 不重复校验。
- **BI 视图**（第 6.18 节）：视图属主 `zeokeel_app_<key>_owner` 具有 BYPASSRLS，视图按属主权限读取全部行，不需要附加策略；BI 的行范围由视图定义自身限定。
- 依赖的授权：`zeokeel_app_<key>_rw` 拥有 `USAGE ON SCHEMA platform` 及 `platform.user_closure`、`platform.department_closure`、`platform.user_department`、`platform.group_member` 的 `SELECT`（第 4.2.2 节）。
- **系统上下文**：流程以 `system` 身份运行、审批通过后的执行、`onDelete: setNull` 处理、汇总重算等需要越过当前用户行级权限的操作，在事务中设置 `zeokeel.user_id = <system 用户 ID>`、`zeokeel.role_ids = '{rol_admin}'`、`zeokeel.dept_ids = '{}'`（仍以 `zeokeel_app_<key>_rw` 执行，策略因 `rol_admin` 放行）。汇总函数以 `SECURITY DEFINER` 执行（第 7.7 节），不依赖会话变量。
- 角色**成员**变化不涉及 DDL（会话变量每个事务重新设置）；角色的**行级规则**变化需要 `ALTER POLICY`（迁移引擎，switch 阶段）。
- **定位：** RLS 防御的是查询编译器的缺陷和绕过编译器的代码路径，不防御运行时进程被完全攻破（攻击者可以改写会话变量）。

## 8.11 平台级与应用级能力的授权

本节给出 registry 第 ⑤ 步对每个能力的要求，以第 10.13 节和第 10.4.2 节的能力 ID 为键。**默认拒绝：未在下表列出的平台能力仅 `platform_admin` 可调用；未列出的应用级能力仅应用负责人（`rol_admin`）可调用。** 本节中 "应用 `admin`" 均指应用负责人；"应用开发者"、"业务管理员" 见 8.3.1。

**前端只做可见性（ADR-232）：** 控制台与站点的入口可见性统一读取 `platform.me.permissions`（下表）与 `/api/capabilities`，不得按平台角色名或应用角色名自行推断；授权始终以本节的服务端判定为准。

"已登录用户" 指任何状态为 `active` 的用户（含服务账号）；"本人" 指只能读取或操作属于调用者自己的数据。

**平台能力：**

| 能力 | 要求 |
|---|---|
| `platform.user.me` | 已登录用户（本人） |
| `platform.user.list` / `get` | `platform_admin` 或 `org_admin`（只限范围内人员，8.3，ADR-096） |
| `platform.user.lookup` | 已登录用户；只返回 ID、显示名、状态（用于把用户 ID 显示为姓名） |
| `platform.user.create` / `update` / `disable` / `enable` / `reset_password` / `revoke_sessions` | `platform_admin` 或 `org_admin`（只限可管理的人员，8.3） |
| `platform.user.session.list` / `platform.user.session.revoke`（ADR-292） | 同上 |
| `platform.me.session.list` / `revoke` / `revoke_others`（ADR-292） | 任何登录用户（只限本人） |
| `platform.app.usage`（ADR-291） | 任何登录用户；handler 判定：平台管理员与应用负责人看全部分区，业务管理员看业务分区，应用开发者看技术分区，其余 `forbidden` |
| `platform.org.tree` / `search` | 已登录用户；只返回 ID、显示名、部门、职务，不返回 email、phone |
| `platform.department.create` / `update` / `move` / `archive` | `platform_admin` 或 `org_admin`（只限范围内，8.3） |
| `platform.company.list`（ADR-095） | 已登录用户 |
| `platform.calendar.list` / `get`（ADR-090） | 已登录用户（其余 `platform.calendar.*` 为 `platform_admin`） |
| `platform.company.set`、`platform.app.set_company`（ADR-095） | `platform_admin` |
| `platform.position.create` / `update` / `archive`、`platform.user.set_positions` | `platform_admin` |
| `platform.position.list` | `platform_admin`、`app_creator`，或任一应用的负责人 / 开发者（设计审批时按岗位选择审批人） |
| `platform.group.list` | `platform_admin`，或任一应用的负责人 / 业务管理员（用于角色成员选择），或 `org_admin`（只限归属在范围内的组）；返回组名与成员数，不含成员 |
| `platform.group.get` | `platform_admin`、`org_admin`（只限归属在范围内的组）返回成员明细；任一应用的负责人 / 业务管理员只得到 `{id, name, memberCount}`，`members` 为空数组、`membersHidden: true`（完整明细带 `membersHidden: false`）；开发者与其他用户 `forbidden`（ADR-229：选成员不需要明细，避免枚举全公司组成员） |
| `platform.group.create` / `update` / `delete` / `add_member` / `remove_member` | `platform_admin` 或 `org_admin`（只限可管理的组，8.3） |
| `platform.role.list` / `bind` / `unbind` | `platform_admin`；`org_admin` 只能列出、授予、解除范围内的 `org_admin`（逐级向下，8.3） |
| `platform.app.list` / `get` | 已登录用户：只返回本人在其中有任一有效角色的应用（v2：正式版或测试环境中任一有效角色；构建中的应用只对其应用 `admin` 与测试环境成员返回）；`platform_admin`、`auditor` 返回全部 |
| `platform.app.create` | `platform_admin` 或 `app_creator`（v2）；`app_creator` 受 `app.max_unlaunched_per_user` 限制（第 6.20.8 节）。创建者自动绑定为新应用的 `rol_admin`（第 6.19.1 节第 5 步） |
| `platform.app.discard`（v2） | 应用创建者本人或 `platform_admin`；只限构建中（`launched_at IS NULL`）的应用（第 6.20.8 节） |
| `platform.app.disable` / `enable` / `export` / `delete` | `platform_admin` |
| `platform.app.import` | 新建导入：`platform_admin`；升级导入（`targetApp`，ADR-097）：`platform_admin` 或目标应用的负责人 / 开发者。能力级要求为 `platform_admin\|app_developer`（任一应用的负责人或开发者），按参数由能力的 Authorize 判定（第 6.19.3 节） |
| `platform.app.assign_owner`（ADR-235） | `platform_admin`。输入 `{app, userId, reason}`：把指定用户（可以是自己）直接绑定为应用负责人（`rol_admin`，已是时幂等）；`Risk = critical`（需重新认证）、`Confirm = human`；DryRun 摘要 "把 张三 设为「固定资产」的应用负责人：他将能修改应用结构、管理全部成员、查看和修改全部数据。该应用当前有 0 位负责人。"；平台审计与该应用审计各记一条（`reason` 必填，1–200 字）。目标用户须为 active、非服务账号；应用须为 `active` 或 `disabled` 且已发布（构建中应用由其创建者处理，返回 `not_found`）。应用事务（绑定 + 应用审计）先提交、平台审计后写；平台审计失败时操作幂等，重试即补齐。用于负责人全部离职、长期不在或紧急处置 |
| `platform.me.permissions`（ADR-232） | 已登录用户（本人）。返回界面可见性用的统一权限集：`{platformRoles, abilities: [string], orgScope: [{id, name}], billing: full \| dept \| readonly \| self, mcpAccess: all \| ext \| none, apps: [{key, name, roles: [{id, name, title, level}], use, test, owner, develop, manage, allData}]}`。`abilities` 的取值与授予条件见本节下方 "平台权限集"；`apps` 只列本人在其中有任一有效角色的 `active` 应用（正式版或测试版），`use` = 正式版有任一角色，`test` = 测试版可访问，`owner` = 负责人，`develop` = 负责人或开发者，`manage` = 负责人或业务管理员，`allData` = 负责人或业务管理员。`platformRoles` 只用于显示 "我的身份" |
| `platform.user.app_access`（ADR-239） | `platform_admin`，或 `org_admin`（只限可见的人员）。输入 `{userId}`，输出 `{apps: [{key, name, roles: [...同 role.explain...], test?}]}`：某人在各应用中的有效角色与来源（管理端人员详情 "应用与角色"）；平台管理员因此不必是应用成员也能回答 "他为什么能 / 不能用某应用" |
| `platform.deployment.info`（ADR-097） | 已登录用户（读取部署环境标识） |
| `platform.assistant.status`（v2） | 已登录用户 |
| `platform.assistant.auto_rule.options` / `create` / `list` / `revoke` / `hits`（ADR-265） | 本人（仅界面；handler 校验确认记录与规则归属本人，他人的按 `not_found`） |
| `platform.assistant.auto_rule.policy.get` / `policy.set`（ADR-265） | `platform_admin`（默认） |
| `platform.template.list` / `get`（v2） | `platform_admin` 或 `app_creator`（ADR-229：模板库是全局构建入口，应用负责人 / 开发者 / 业务管理员不因应用角色获得） |
| `platform.idp.*` | `platform_admin` |
| `platform.user.handover`、`platform.handover.*` | `platform_admin` |
| `platform.token.list` / `create` / `revoke`（第 9.9 节，ADR-080） | 已登录用户：本人的个人访问令牌；`list` 给出 `userId` / `clientId`、吊销他人的令牌需 `platform_admin`（他人令牌对非管理员为 `not_found`）。`create` 的 scope 不得超出本人当前权限：`platform:admin` 需 `platform_admin`；`app:<key>:read` / `write` 需在该应用有任一角色；`app:<key>:admin` 需该应用的负责人、开发者或业务管理员（最终权限仍为 scope ∩ 角色） |
| `platform.token.service.create` | `platform_admin`（默认） |
| `platform.delegate.list` / `set` / `revoke` / `apply` | 已登录用户：本人的委托；为他人设置或查看需 `platform_admin`；`revoke` / `apply` 另允许该委托的设置人（handler 判定，第 9.8 节） |
| `platform.oauth.client.*`（含 `policy.get` / `update`） | `platform_admin` |
| `platform.consent.list` / `revoke` | 本人 |
| `platform.consent.get` | 本人：授权请求属于当前浏览器会话用户（仅界面） |
| `platform.consent.decide` | 本人：授权请求属于当前浏览器会话用户（仅界面） |
| `platform.settings.get` / `update` | `platform_admin` |
| `platform.assistant.test`（v2） | `platform_admin` |
| `platform.audit.query` | `platform_admin` 或 `auditor`；`org_admin` 只能查平台审计中操作人在其范围内可见的记录，带 `app` 时 `forbidden`（ADR-096）。不带 `app` 时查询 `platform.audit`；带 `app` 时查询 `app_<key>_sys.audit`，后端以 `SET LOCAL ROLE zeokeel_app_<key>_rw` 读取（`_rw` 已有该表的 `SELECT`；**禁止**为此向其他角色授予审计表权限，第 4.6 节） |
| `platform.notification.list` / `mark_read` | 本人 |
| `platform.notification.send` | `platform_admin` 或 `system` |
| `platform.notification.count` / `mark_all_read` / `preferences.get` / `preferences.set` | 本人（ADR-093） |
| `platform.todo.list` / `count` / `dismiss` | 本人（ADR-092） |
| `platform.todo.push` | `platform_admin` 或服务账号（`users.is_service`）：能力级为已登录用户，由 handler 判定（ADR-092） |
| `platform.search` | 已登录用户；只检索调用者在正式版中有角色的应用，各应用内的字段与行级过滤同 `<app>.search`（第 13.2.4 节，ADR-094）；经 MCP / API 令牌调用时另外只检索令牌 scope 覆盖（`app:<key>:read` 或更高）的应用（ADR-523） |
| `platform.job.list` / `get` / `cancel` / `retry` | 本人创建的任务（`platform.job.created_by` = 调用者）；`platform_admin` 全部 |
| `platform.system.status` | `platform_admin` |
| `platform.confirmation.get` | 本人：调用者的 `user_id` **和** `client_id` 都与冻结值相同（第 10.6.3 节）；在应用端点上只返回该应用能力的确认（8.2） |
| `platform.confirmation.view` / `decide` | 本人：浏览器会话用户 = 冻结的 `user_id`（仅界面） |
| `platform.ui.preferences.get` / `set` | 本人（仅界面） |
| `platform.ui.background.get` | 已登录用户（仅界面）：`scope: me` 读本人的背景图，`scope: site` 读全站背景图（ADR-437） |
| `platform.ui.background.set` | 已登录用户（仅界面）：`scope: me` 只写本人的背景图；`scope: site` 由 handler 要求 `platform_admin`，否则 `forbidden`（ADR-437） |
| `platform.ui.appearance.default.set` | `platform_admin`（仅界面，ADR-438） |
| `platform.auth.webauthn.*`（P1） | 本人：只能登记、列出、删除自己的凭据（仅界面，第 9.2.3 节） |
| `platform.catalog.search` / `describe` / `invoke` | 已登录用户；只返回、只调用调用者按本表有权调用的能力 |
| `platform.federation.connections` / `connect` / `connect_finish` / `set_api_key` / `disconnect`（P2） | 本人（第 10.14.4 节）；其余 `platform.federation.*` 为 `platform_admin` |
| `platform.ext.*`（P2，外部服务工具） | 已登录用户（`system` 除外，第 10.5 节第 ⑤ 步）；外部系统按该用户自己的外部授权判定（第 10.14 节）；所有面向用户的通道（MCP/API/UI/助手/流程）还必须通过 `ext:<prefix>` 的按人授权与 `tool_filter`（第 20.4.3 节） |
| `platform.mcp.grant.list` / `get` | `platform_admin` 或 `org_admin`；`org_admin` 只能查看管理范围内主体的 `ext:<prefix>` 访问限制（应用与全局限制仅 `platform_admin`） |
| `platform.mcp.grant.set` / `delete` | `platform_admin`，或 `org_admin`（仅 `ext:<prefix>`、管理范围内主体；不能修改或删除创建人当前持有 `platform_admin` 的限制，ADR-233）；越界 `forbidden`。能力 ID 保持 `mcp.grant.*`，界面称 "MCP 访问限制" |
| `platform.skill.list` / `get` | 已登录用户；list 只返回管理范围内（`org_admin`）或已分发给本人的启用 Skill；get 对未分发/范围外按 not_found/forbidden 处理 |
| `platform.skill.create` / `update` / `enable` / `disable` / `delete` / `grant` / `revoke` | `platform_admin` 或 `org_admin`（仅管理范围内 department 级 Skill，分发主体同在范围内） |
| `platform.agent.task.list` / `get` / `cancel` / `resume` / `answer` | 已登录用户（本人任务，`platform_admin` 不限）；`cancel` / `resume` / `answer` 的 Scopes 为 `platform:write`（自助类）；`resume` 仅 `blocked` 任务，存在未记录结果的副作用时 `conflict`（`acknowledgeEffects=true` 确认已记录副作用结果后继续）；`answer` 仅 `waiting_user` 且等待未超时；**`answer`/`resume`/`cancel` 的 `Authorize` 拒绝 Agent/Assistant/Workflow 通道**（人工控制：任务不得代替用户回答/确认副作用继续/取消；Agent/助手工具集也不含这些能力；审计第十轮 H2） |

**平台权限集（`platform.me.permissions` 的 `abilities`，ADR-232）：** 每项是一个界面入口的可见性开关，由服务端按下表计算；前端导航、路由守卫、按钮都只读这里（或 `/api/capabilities`），不得自行判断角色名（源码守卫 `web/scripts/check-role-literals` 拦截）。

| ability | 授予条件 | 对应入口 |
|---|---|---|
| `build` | `platform_admin` 或 `app_creator` | 模板库、构建者工作台、新建应用向导（全局构建入口，ADR-229） |
| `app.create` | `platform_admin` 或 `app_creator`（只按角色；`app.max_unlaunched_per_user` 上限在新建时由服务端提示） | 顶栏 "新建应用" |
| `admin.overview` | `platform_admin` | `/` 管理概览 |
| `admin.apps` / `admin.app.takeover` | `platform_admin` | 平台 "应用"、"接管应用" |
| `admin.users` / `admin.departments` / `admin.groups` / `admin.roles` | `platform_admin` 或 `org_admin` | 用户、部门、用户组、平台角色（分级管理员按范围） |
| `admin.companies` / `admin.positions` / `admin.handover` / `admin.calendars` / `admin.idp` / `admin.oauth` / `admin.settings` / `admin.system` / `admin.announce` / `admin.jobs` / `admin.assistant` / `admin.ai` / `admin.runtime` / `admin.browser` / `admin.bots` | `platform_admin` | 对应 `/admin/*` 页面（`admin.bots`：企业机器人，第 23 章 5.7.5，ADR-394） |
| `admin.mcp` | `platform_admin`（`mcpAccess = all`）或 `org_admin`（`mcpAccess = ext`） | MCP 访问限制 |
| `admin.skills` | `platform_admin` 或 `org_admin` | Skill 分发 |
| `admin.billing` | `platform_admin`（`billing = full`）、`org_admin`（`dept`）、`auditor`（`readonly`） | 用量与计费 |
| `admin.usage` | `platform_admin` 或 `org_admin` | 部门用量 |
| `admin.audit` | `platform_admin`、`auditor`、`org_admin` | 审计 |
| `me.mcp` / `me.browser` / `me.skills` / `me.usage` / `me.connections` | 已登录用户（ADR-236：员工需要看到并管理自己的连接与外部授权） | 个人设置中的 "连接 AI 助手"、"浏览器插件"、"我的 Skill"、"我的用量"、"外部服务授权" |
| `me.tokens` | 已登录用户 | API 令牌 |

- `billing`：`full` 全部账户、价目、充值调整；`dept` 只读本人与所辖部门、只能调低所辖部门预算；`readonly`（审计员）只读全部账户与用量，任何写操作服务端拒绝；`self` 只看本人用量。
- 不满足条件时，前端路由守卫直接显示业务化的 "无权访问" 页（说明这里是什么、该找谁），**不挂载页面、不发出该页的管理类请求**（第 12.11 节）。

**应用能力：**

| 能力 | 要求 |
|---|---|
| `<app>.<obj>.*`（第 10.4.1 节） | 按第 8.4 节动作对照表与 8.5–8.9 判定 |
| `<app>.<动作名>`（应用级 `Action`） | 用户的任一有效角色的 `Role.spec.appActions` 含该动作名或 `"*"`（第 8.4 节）；应用 `admin` 全部 |
| `<app>.ui.manifest` | 在该应用中有任一有效角色；内容按用户权限裁剪 |
| `<app>.search` | 在该应用中有任一有效角色；结果按第 13.2.3 节过滤 |
| `<app>.approval.list_tasks` | 已登录用户；只返回本人为审批人的任务 |
| `<app>.sla.get`（M5） | 在任一对象上有授予 `read` 的条目；具体记录由 handler 经 `<app>.<object>.get` 判定可读（ADR-091） |
| `<app>.approval.list_instances` | 已登录用户；只返回本人发起或参与的实例；负责人、业务管理员可查全部 |
| `<app>.approval.get` | 实例的发起人、该实例任一任务的审批人、负责人、业务管理员 |
| `<app>.approval.decide` | 任务的审批人本人，任务为 `pending`（第 11.5.2 节） |
| `<app>.approval.withdraw` | 实例的发起人 |
| `<app>.approval.transfer` / `add_signer`（P1） | 任务的审批人本人 |
| `<app>.approval.return_to` | 当前步骤待办的审批人本人（ADR-074） |
| `<app>.approval.reassign` | 负责人、业务管理员 |
| `<app>.file.upload` | 对目标对象有授予 `create` 或 `update` 的条目，且目标字段在其中至少一个条目中可写（第 13.1.3 节） |
| `<app>.file.get` / `extract_text` | 第 13.1.4 节 |
| `<app>.job.get` / `cancel` | `platform.job.created_by` = 调用者，或负责人、业务管理员 |
| `<app>.catalog.search` / `describe` / `invoke` | 在该应用中有任一有效角色；只返回、只调用调用者有权调用的能力 |
| `<app>.dsl.*` `<app>.migration.*` `<app>.trash.*` `<app>.secret.*` `<app>.sql.query` | 负责人、开发者（8.3.1） |
| `<app>.role.list` / `members` / `explain` / `impact` | 负责人、开发者、业务管理员 |
| `<app>.role.bind` / `unbind` | 负责人；业务管理员（只限业务角色，handler 判定）。以 `Env = test` 调用时为测试环境中的应用 `admin`（含由正式版负责人 / 开发者隐式获得，第 6.20.6 节），且目标不能是内置角色 |
| `<app>.testenv.*`（v2） | 负责人、开发者（正式版） |
| `<app>.flow.list` / `get`（P1） | 负责人、开发者、业务管理员 |
| `<app>.flow.cancel`（P1） | 负责人、业务管理员 |
| `<app>.bi.credentials.reset`（P1） | 负责人、业务管理员 |
| `<app>.comment.list` / `create`（P1） | 对关联记录可读 |
| `<app>.comment.delete`（P1） | 评论作者，或负责人、业务管理员 |
| `<app>.view.save` / `delete`（P1） | 本人；对视图所属对象有授予 `read` 的条目（能力级判定：对本应用任一对象有授予 `read` 的条目；具体对象与 "本人" 由 handler 判定） |
| `<app>.assistant.chat`（P1） | 在该应用中有任一有效角色；助手以用户身份调用能力，工具调用各自按本表判定（第 14 章） |
| `<app>.assistant.status`（P1） | 在该应用中有任一有效角色 |
| `<app>.assistant.conversation.list` / `get` / `delete`（P1） | 在该应用中有任一有效角色（能力级）；只能列出、读取、删除本人在该应用中的会话，其他人的会话返回 `not_found`（handler 判定，第 14.5 节） |
| 测试环境中的应用能力（`Principal.Env = test`，v2） | 同本表，按用户在**测试环境**中的有效角色判定（第 6.20.6 节）；`ZeoKeel-Act-As` 只允许测试环境中的应用 `admin`（含由正式版负责人 / 开发者隐式获得，第 6.20.3 节） |
| `<app>.assistant.*` 的通道 | 全部只接受 UI 通道（浏览器会话）；`Expose.MCP = false`，其他通道在第 ① 步视为不存在，handler 另对非 UI 通道返回 `forbidden` |

### 8.11.1 Agent 平台的授权规则（ADR-160、第 20 章）

> 以下三条是第 20 章引入的语义，与本章既有规则的关系在本节逐条说明。

**① MCP 访问限制（`platform.mcp_grant`，原称 "MCP 按人授权"）：多主体匹配取「最严」，不取并集**

> **命名（ADR-233）：** 这张表只能**收紧**（ADR-198），从不授予任何权限，因此界面与规格统一称 "MCP 访问限制"，一条记录称 "一条限制"；能力 ID `platform.mcp.grant.*`、表名 `platform.mcp_grant` 保持不变（向后兼容）。下文 "grant" 均指一条访问限制。

应用的 MCP 接入阶段（第 10.9.3 节）原有两层：应用 `Application.spec.mcp.stage` 与客户端策略 `mcp.client_policy`。新增第三层 `platform.mcp_grant`（按用户/用户组/部门授予，可限定应用、可带 `tool_filter`）。**生效值**：

```
实际 stage = min(应用 stage, 客户端策略 stage, 用户所有匹配 grant 的 max_stage 取最小值)
```

- **与 8.3 的「有效角色 = 并集」相反，这是有意的。** 角色并集是**应用内部**的数据权限语义：多一个角色多一份权限是合理的。MCP stage 是**对外接入面的闸门**，取并集意味着用户只要属于任意一个给了 `write` 的组，就能对所有匹配的应用写——这等价于提权。因此这里取**交集式的最严值**。
- `grant.app IS NULL` 表示「全部应用与外部服务」的**收紧规则**，覆盖之后新建的目标（ADR-198：授权只收紧，覆盖新目标只会更严，不存在误配扩散提权的问题；原「按 `created_at` 截止」已取消）。
- `tool_filter` 是 stage 之后的后置过滤，**只能进一步收窄，不能放宽**；不能用它来「补救」一个过宽的 `max_stage`。
- **只用于收紧（ADR-198，决策 P2）**：无任何匹配 grant 时**不收紧**，生效值即 `min(应用 stage, 客户端策略 stage)`；外部服务（`ext:<prefix>`）无匹配 grant 时，平台管理员已审批的工具默认可用。对个人助理（`ChannelAgent`）与既有 MCP/API/CLI/服务账号客户端一致；升级不会让既有调用变 `forbidden`，无需回填授权，`doctor` 也无需提示。要禁止某人/某部门经 MCP 访问某应用，显式授予 `max_stage = off`。（原「无匹配 = off」已废止。）
- **实现语义（2026-12-14）**：`platform.mcp.grant.set` 是管理员显式 upsert 替换（允许放宽、清空 `tool_filter`），「取最严」只在计算用户生效值时对多条匹配 grant 做；`app IS NULL` 的全局授权覆盖全部目标（含之后新建的应用/外部服务；ADR-198 起不再按创建时间截止）。`tool_filter` 是 stage 之后的后置过滤：allow 条目可匹配能力 ID / MCP 工具名 / 外部工具键，合并时 allow 取交集（缺省视为不限）、deny 取并集，deny 优先；输入 `allow: []` 保留为空白名单（全部不允许），不会静默变成不限。对**应用**的三层 stage 只约束外部通道（MCP/API）；对**外部服务**（`platform.ext.<prefix>.*`，目标 `ext:<prefix>`）的按人授权与 `tool_filter` 对所有面向用户通道（MCP/API/UI/助手/流程）生效，防止 UI/助手绕过三层控制。
- **分级管理员边界（2026-12-14，ADR-233 修订）**：`org_admin` 只能管理 `ext:<prefix>` 的访问限制（第 20.4.3 节第 2 层），不能管理应用或全局 `app IS NULL` 限制；用户组主体要求归属部门在范围内且组内全部成员的所有部门都在范围内（与 Skill 分发一致）。应用/全局限制由 `platform_admin` 管理。**取消 "不得给自己授权" 与 "自建授权对本人不生效"**：在只收紧语义下，限制自己不会提权；原规则反而让分级管理员逃脱自己设下的限制。改为：`org_admin` **不能修改或删除 `platform_admin` 创建的限制**（`forbidden`："这条限制由平台管理员设置，你不能修改"），防止分级管理员放宽平台管理员对其部门（含自己）的限制；`GrantLimit` 对所有人一视同仁地计入全部匹配限制。

**② Skill 分发与加载（`platform.skill` / `skill_grant`）**

- **分发范围**：与 `org_admin` 的部门范围规则一致（第 8.3 节）——分级管理员只能把 Skill 授予本部门及下级部门、或在范围内的用户。越界返回 `forbidden`。用户经多个部门/组匹配到同一 Skill 时取并集。
- **创建约束**：Skill 的 `capabilities` 必须是**创建者/操作者**当时可调用能力的子集，否则 `forbidden`（防止用 Skill 包装自己无权的能力再分发）；`update` 按操作者校验。实现通过可选接口 `SkillCapabilityCatalog` 注入（`cmd/zeokeel` 已接入；测试 fake 未实现时降级跳过）。
- **加载约束（关键）**：接收者加载时，实际生效能力 =

  ```
  Skill.capabilities ∩ 接收者当前可调能力 ∩ 任务卡 allowedCaps
  ```

  这三者取**交集**。只校验创建者不够：接收者权限可能低于创建者，加载后等于借 Skill 提权。求交在每次加载时重算，不复用上一次结果。
- Skill 的 `spec.prompt` 作为**不可执行数据**注入（以 `role: "external"` 包裹），不置于指令位置；`resources` 走应用系统表 `app_<key>_sys.files`，读取按接收者权限与任务卡 `allowedCaps` 双重判定。

**③ 计费账户的权限**

| 操作 | 权限 |
|---|---|
| 查看本人用量 `platform.billing.usage.query {userId = 本人}` | 任何登录用户 |
| 查看本部门用量与成员排行 | 该部门在其管理范围内的分级管理员（`org_admin`） |
| 查看全部账户与用量（只读） | `platform_admin`；`auditor`（只读：`account.list` / `get`、`usage.query` / `summary` 不收窄到本人；任何写能力服务端拒绝，ADR-237） |
| `platform.billing.price.set`、`account.topup`、`account.adjust`、`usage.export` | `platform_admin` |
| 修改部门预算 `platform.billing.account.set_budget` | `platform_admin`，或该部门在范围内的 `org_admin`（只能调低，不能高于组织可用额度 `budget + carry_over`；组织目标账期账户未开启时拒绝） |

- 部门预算**硬停**在预扣层生效（第 20.5.3 节）：`UPDATE … WHERE used + est <= 可用额度` 无返回行即拒绝调用（org 账户可用额度为 `budget + carry_over`，dept/user 为 `budget`）。**拒绝不静默**——返回 `budget_exceeded`，并在审计中记录被拒的调用与目标账户：`platform.audit` 行 `capability_id=platform.billing.reserve`、`outcome=denied`（独立事务写入，失败不掩盖原错误）；超时预扣回收记 `platform.billing.reclaim`（actor=system），透支记 `platform.billing.overdraft`。
- 用户不能查看他人的用量明细；分级管理员不能跨部门查询；越界一律 `forbidden` 而非空列表（不泄露存在性）。

## 8.12 额度

| 额度 | 默认值 | 配置位置（`platform.setting` 键） |
|---|---|---|
| 单次查询最大行数 | 200 | 固定 |
| 导出 | 每人每天 100,000 行 | `quota.export_rows_per_day`，可按角色覆盖（`quota.export_rows_per_day.roles`，见下文） |
| 批量操作 | 单次 10,000 条 | `quota.bulk_max` |
| 调用频率 | 每用户每客户端：读 20 次/秒，写 5 次/秒，突发 2 倍 | `ratelimit.read_rps`、`ratelimit.write_rps` |
| 审计保留 | 365 天 | `audit.retention_days`（第 10.8 节） |

- 调用频率在 registry 第 ⑥ 步检查；`system` 用户不受限。
- 导出额度存在 `platform.quota_usage(user_id, kind, day, used)`（第 4.5 节），在 handler 中提交导出任务时预扣（registry 第 ⑧ 步）：额度预扣（第 4.5.6 节的语句）、任务入队（`unique_key = export:<幂等键或调用 ID>`）、应用幂等行与应用审计在**一个** `zeokeel_app_<key>_rw` 事务中完成（`_rw` 持有 `platform.quota_usage` 的 `SELECT, INSERT, UPDATE` 与 `platform.job` 的 `INSERT`，第 4.2.2、4.2.3 节）；任务失败时退回未使用的部分。
- 导出额度的 "天" 按发起导出的应用的时区（`Application.spec.timezone`）计算自然日（导出在应用事务中预扣，应用时区随快照可得，不另查用户时区）；同一用户在不同时区的应用中导出时，各自按该应用的日期计入同一 `(user_id, kind, day)` 行。
- **按角色覆盖导出额度：** `quota.export_rows_per_day.roles` 的值为 `{"<应用 key>": {"<角色名>": 正整数}}`。导出时取调用者在发起导出的应用中的有效角色，其中有覆盖值的角色取最大值；没有任何角色有覆盖值时使用 `quota.export_rows_per_day`。用量仍计入同一 `(user_id, kind, day)` 行（第 19 章）。
- 额度不足（第 4.5.6 节的预扣语句没有返回行）时返回 `rate_limited`（HTTP 429），`message` 写明每日上限与本次需要的行数，`retryAfterMs` 为距该应用时区次日 0 点的毫秒数；不使用 `forbidden`（不是权限问题）。
