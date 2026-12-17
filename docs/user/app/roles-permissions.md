# 权限与数据范围

规格依据：第 5.6 节（`Role`）、第 8 章（权限模型）。

## 1. 权限的层次

| 层 | 判定内容 |
|---|---|
| OAuth scope | 外部客户端被授权做什么（只对 MCP 客户端，见 [接入 AI](../ai/mcp-clients.md)） |
| 平台角色 | 平台管理员、审计员 |
| 功能权限 | 能否对某对象执行某动作 |
| 行级权限（数据范围） | 能看见、能操作哪些记录 |
| 字段权限 | 能读、能写哪些字段 |
| 动作条件 | 针对具体记录的 CEL 条件（`when`） |
| 额度 | 调用频率、导出行数、批量条数 |

（第 8.1 节）后端每一层都会校验；数据库还有行级安全策略（RLS）兜底（第 8.10 节）。

## 2. 应用角色

| 角色 | 说明 |
|---|---|
| 应用管理员（`admin`，内置） | 该应用的 DSL、迁移、角色成员、回收站，以及全部数据、全部动作，无字段限制 |
| 自定义角色 | DSL 中的 `Role` 资源 |

- 角色名 `admin` 保留给内置管理员，DSL 中不能定义。
- 平台管理员**不会**自动获得应用的数据权限（第 8.3 节）。

## 3. `Role` 示例

```yaml
apiVersion: paas.example.com/v1
kind: Role
metadata:
  name: sales
  title: 销售
spec:
  permissions:
    - objects: [customer, opportunity, opportunity_line]
      actions: [read, create, update]
      rows:                                  # 多项之间为"或"
        - scope: owner
        - scope: subordinates
        - scope: department
      fields:
        deny: [phone]                        # 不可读也不可写
        readOnly: [amount]                   # 可读不可写
    - objects: [customer]
      actions: [read, assign]                # 公海：查看并领取无负责人的客户
      rows:
        - filter: "!has(self.owner_id)"
    - objects: [opportunity]
      actions: [win, lose]
      rows:
        - scope: owner
      when: "!has(self.discount) || self.discount <= 0.2 || user.hasRole('sales_manager')"
  appActions: [calc_forecast]                # 可执行的应用级动作
  members:                                   # 默认成员，仅在从模板新建或导入应用时写入
    departments: []
    groups: []
```

## 4. 权限条目

`permissions` 中的每一项是一个权限条目（第 8.4 节）：

| 字段 | 说明 |
|---|---|
| `objects` | 对象名列表，或 `"*"`（本应用全部对象） |
| `actions` | 动作列表，见下表，或 `"*"` |
| `rows` | 数据范围列表，见第 5 节；省略表示全部；对 `create` 无意义 |
| `fields.deny` | 不可读也不可写的字段 |
| `fields.readOnly` | 可读不可写的字段 |
| `when` | 针对具体记录的 CEL 条件，见第 7 节 |

| 动作 | 授予的操作 |
|---|---|
| `read` | 查询、详情、聚合；也是查看历史、共享列表、下载附件、读取评论的前提 |
| `create` | 新建；导入中的新建 |
| `update` | 编辑；批量更新；导入中的更新 |
| `delete` / `restore` | 删除、批量删除 / 恢复 |
| `assign` | 修改负责人：转移负责人；对无负责人的记录指派给自己即 "公海领取" |
| `export` | 导出（另需 `read`，导出内容按读权限裁剪） |
| `history` | 查看变更历史（另需对该记录可读） |
| `share` | 共享、取消共享、查看共享列表 |
| 流转名 | 该流转、批量流转 |
| 对象级动作名 | 该动作 |

**应用级动作**（不属于任何对象）不用权限条目授予，而用 `spec.appActions`（动作名列表或 `"*"`）。

## 5. 数据范围（`rows`）

| scope | 记录集合 |
|---|---|
| `all` | 全部 |
| `owner` | 负责人是我 |
| `subordinates` | 负责人是我的（直接或间接）下属 |
| `department` | 负责人属于我所在的任一部门或其下级部门 |
| `created_by_me` | 我创建的 |
| `field` | 指定的 user / multiuser 字段包含我：`{scope: field, field: approver}` |
| `filter` | CEL 条件（可翻译子集），如 `"!has(self.owner_id)"` |

（第 8.5 节）`filter` 只能使用 [可翻译子集](validation-cel.md#7-可翻译为-sql-的子集)。

**无负责人（公海）**要写成 `!has(self.owner_id)`，不能写 `self.owner_id == null`。

## 6. 多个角色、多个条目如何组合

用户在一个应用中的有效角色 = 直接绑定 + 所在用户组绑定 + 所在部门绑定的并集（第 8.3 节）。

**读**（第 8.8 节）：

1. 可见记录 = 所有授予 `read` 的条目的数据范围之并集，再加上共享给我的有效记录。
2. 字段 f 在记录 r 上可读：存在授予 `read`、r 在其范围内、且未 deny f 的条目。
3. **过滤、排序、聚合、检索**只能使用在**所有**授予 `read` 的条目中都未被 deny 的字段，否则返回 `forbidden`。

**写**（update / delete / restore / assign / 流转 / 动作）：

1. 存在授予该动作的条目，记录在其范围内，且其 `when`（如有）为真；流转另需满足 `transitions[].roles`。
2. 记录可读但没有写权限时返回 `forbidden`；不可读时返回 `not_found`。
3. 可写字段 = 满足条件的条目中既未 deny 也未 readOnly 的字段。

**永远不可写的字段：** 系统列（负责人只能通过 `assign` 修改）、公式、汇总、自动编号、状态字段（只能通过流转修改）。

## 7. 动作条件（`when`）

- 在内存中针对具体记录求值，可以使用全部 CEL 功能，变量为 `self`、`user`、`input`、`now`。
- 例：`self.total < 50000.0 || user.hasRole('director')`。
- 对 `create`，`self` 为请求中提供的字段。求值出错视为不满足。
- **对 `read` 动作设置 `when` 是校验错误**（读权限必须能翻译成 SQL，用 `rows.filter`）。

（第 8.7 节）

## 8. 手动共享

用户可以把单条记录共享给用户、用户组或部门，可设到期时间，级别为 `read` 或 `edit`（第 8.9 节）：

- 发起共享需要：有授予 `share` 的条目且记录在其范围内，并且**通过角色**对该记录有 `update` 权限。被共享者不能再次共享。
- 被共享者必须对该对象至少有一个授予 `read` 的条目，共享才生效。
- 部门共享只对该部门的直属成员生效，不含下级部门。
- `edit` 级共享只允许编辑，不授予删除、恢复、指派、共享、流转和动作。
- 过期的共享等同于不存在。

## 9. 成员管理

"应用管理 → 角色"（`<app>.role.list` / `members` / `bind` / `unbind`，第 8.3 节）：

- 成员类型：用户、用户组、部门（可选择是否包含下级部门）。
- 绑定与解绑风险为高，需要确认。
- **不能移除最后一个应用管理员**：解绑后若没有任何人具有应用管理员角色，操作被拒绝。
- 成员变更不涉及 DSL 发布，不回写 DSL；DSL 中的 `members` 只在从模板新建或导入应用时使用。
- 成员变更后平台会通知所有实例刷新有效角色缓存（缓存本身最长 60 秒）。

## 10. 额度

| 额度 | 默认值 |
|---|---|
| 单次查询最大行数 | 200 |
| 导出 | 每人每天 100,000 行（按应用时区的自然日） |
| 批量操作 | 单次 10,000 条 |
| 调用频率 | 每用户每客户端：读 20 次/秒，写 5 次/秒 |

超出时返回 `rate_limited`（第 8.12 节）。额度由平台管理员在平台设置中调整。
