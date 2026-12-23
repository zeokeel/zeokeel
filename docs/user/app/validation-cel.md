# 校验规则与 CEL

规格依据：第 5.5.5 节（校验规则）、第 5.15 节（CEL 环境）、第 8.6 节（可翻译子集）。

CEL（Common Expression Language）是 DSL 中唯一的表达式语言，用于校验规则、公式、守卫、审批条件、行级权限条件、表单显隐、流程表达式。

## 1. 校验规则（`x-zeokeel-validations`）

写法参照 Kubernetes 的 `x-kubernetes-validations`。可以写在对象的 `spec.schema` 下（对象级），也可以写在单个字段下（字段级）。

```yaml
spec:
  schema:
    properties: { ... }
    x-zeokeel-validations:
      - rule: "!has(self.discount) || self.discount <= 0.3 || (has(self.reason) && size(self.reason) > 0)"
        message: 折扣超过 30% 必须填写理由
        reason: FieldValueRequired
        fieldPath: .reason
      - rule: "self.customer == oldSelf.customer || oldSelf.stage == 'lead'"
        message: 线索阶段之后不能更换客户
        reason: FieldValueForbidden
        fieldPath: .customer
```

| 键 | 必须 | 说明 |
|---|---|---|
| `rule` | 是 | CEL，结果为 bool，`true` 表示通过 |
| `message` | 是 | 失败提示，面向用户和模型 |
| `messageExpression` | 否 | CEL，结果为 string 的动态提示；出错或为空时使用 `message` |
| `reason` | 否 | `FieldValueInvalid`（默认）/ `FieldValueRequired` / `FieldValueForbidden` / `FieldValueDuplicate` |
| `fieldPath` | 否 | 错误归属的字段，如 `.reason` |
| `optionalOldSelf` | 否 | 默认 `false`，见下文 |
| `when` | 否 | 平台扩展：`create` / `update` / `always`（默认） |

### 1.1 变量

- 对象级规则：`self` 是写入后的记录，`oldSelf` 是写入前的记录。
- 字段级规则：`self` 是该字段写入后的值；只在该字段有值时执行。

### 1.2 状态转换规则（引用 `oldSelf` 的规则）

- 默认：新建时**不执行**，更新时执行。
- `optionalOldSelf: true`：新建时也执行。此时 `oldSelf` 是 optional 类型，必须用 `oldSelf.hasValue()` 判断、`oldSelf.value()` 取值：

  ```yaml
  - rule: "!oldSelf.hasValue() || self.amount >= oldSelf.value().amount"
    message: 金额不能调低
    optionalOldSelf: true
  ```

- 未引用 `oldSelf` 却设置 `optionalOldSelf` 是校验错误；引用 `oldSelf`、未设置 `optionalOldSelf` 且 `when: create` 的规则永远不会执行，也是校验错误。

### 1.3 执行

- 后端在写入时执行全部规则，所有失败项一次性返回（错误码 `validation_failed`，见 [错误码](../dev/errors.md)）。
- 前端表单同时执行这些规则做即时反馈；提交后以后端结果为准。
- 规则求值出错（例如访问不存在的字段、类型错误、超出成本上限）**视为失败**。

## 2. 空值：一定要用 `has()`

记录中值为空（NULL）的字段**不出现**在 `self` / `oldSelf` 中（第 5.15.1 节）：

| 写法 | 结果 |
|---|---|
| `has(self.discount)` | 有值为 `true` |
| `!has(self.owner_id)` | 无负责人（公海）为 `true` |
| `self.discount == null` | **错误**：字段不存在时求值出错 |
| `self.discount > 0.3` | 字段为空时求值出错 |

推荐写法：`!has(self.discount) || self.discount <= 0.3`。

## 3. 变量

| 变量 | 类型 | 可用位置 |
|---|---|---|
| `self` | 当前记录 | 校验、公式、守卫、审批条件、行级条件、动作条件、表单条件 |
| `oldSelf` | 更新前的记录 | 校验中的状态转换规则 |
| `user` | `{id, roles, departments, primaryDepartment}` | 所有位置（流程中为运行身份对应的用户） |
| `now` | timestamp | 所有位置 |
| `input` | 流转或动作的输入；流程中为实例输入 | 守卫、审批条件、动作条件、流程 |
| `child` | 子记录 | 汇总的 `filter` |
| `event` | 触发流程的 CloudEvents 事件 | 流程（事件触发时） |
| `context` `output` `workflow` `task` `runtime` | Open Workflow 运行时变量 | 流程 |

## 4. 函数库

除 CEL 标准库（字符串、列表、时间戳、`has`、宏 `all` / `exists` / `exists_one` / `map` / `filter`）与 optional 类型外，平台提供：

| 函数 | 说明 |
|---|---|
| `today()` | 应用时区的今天（00:00） |
| `daysBetween(a, b)` | 两个时间相差的整天数（按应用时区日历日） |
| `addDays(t, n)` | 加 n 天（应用时区） |
| `round(x, n)` | 银行家舍入（half-even），保留 n 位小数 |
| `user.hasRole(name)` | 当前用户在本应用中是否拥有该角色 |
| `isSubordinateOf(userId, managerId)` | 是否为下属（含间接下属） |
| `inDepartment(userId, deptId)` | 是否属于该部门或其下级部门 |

- `matches(s, re)` 使用 RE2 语法。
- 类型提示：decimal、money、percent 在 CEL 中是 double，比较时写 `0.3`、`100000.0`；integer 是 int；date 是 timestamp。例：`self.days <= double(daysBetween(self.start_date, self.end_date) + 1)`。

（第 5.15.2 节）

## 5. 求值出错时怎么处理

| 位置 | 出错时 |
|---|---|
| 校验规则 | 视为失败，返回 `message` |
| 公式 | 字段写空并返回警告 |
| 流转 `guard` | 视为 `false`，拒绝并返回 `guardMessage` |
| `Role` 的 `when` | 视为 `false`（不授予） |
| 流转的 `approval.when` | 视为 `true`（需要审批） |
| `Approval` 步骤的 `when` | 视为 `true`（执行该步骤） |
| 审批人表达式 | 该项解析为空 |
| 表单条件 | 视为 `false` |
| 流程表达式 | 当前任务失败（可被 `try` 捕获） |

（第 5.15.1 节）

## 6. 限制

- 每个表达式源码 ≤ 2048 字符。
- 保存时估算成本，估算最大成本超过 10000 的表达式拒绝保存。估算以字段的 `maxLength` / `maxItems` 为上界；未声明时字符串按 4096、列表按 1000 计算。**对字段使用 `matches`、`size`、宏时，应在 Schema 中声明 `maxLength` / `maxItems`。**
- 运行时成本上限 100000，超过则求值失败。

（第 5.15.3 节）

## 7. 可翻译为 SQL 的子集

以下三处的 CEL 会被翻译成 SQL，只能使用可翻译子集（第 8.6 节）：

- `Role` 权限条目 `rows` 中的 `filter`；
- 汇总的 `filter`；
- 有损类型变更的转换表达式。

| 允许 | 说明 |
|---|---|
| `self.<字段>`（汇总过滤中为 `child.<字段>`） | 字段引用 |
| `has(...)`、`!has(...)` | 空值判断（**不能**与 `null` 比较） |
| 字面量 | string、int、double、bool |
| `user.id`、`user.departments` | 只在行级条件中 |
| `==` `!=` `<` `<=` `>` `>=`、`&&` `\|\|` `!`、`+` `-` `*` `/` | |
| `x in [a, b]`、`x in self.<多值字段>` | |
| `startsWith` / `endsWith` / `contains` | |
| `size(...)` | 文本长度或数组元素数 |
| `round(x, n)` | |
| `today()` `addDays` `daysBetween` | 只在行级条件中 |
| `isSubordinateOf`、`inDepartment` | 只在行级条件中 |

- 汇总过滤与类型转换表达式中不能使用 `user.*` 和时间函数。
- 宏、`matches`、`user.hasRole`、跨对象访问等不在表中的结构，出现在这三处时校验失败。

## 8. 保存时的检查

保存草稿时，平台对每个表达式做编译、类型检查与成本估算，一次报出所有表达式的问题（第 5.16 节第 6 步）：

- 字段名写错、类型不匹配（例如拿 money 字段与字符串比较）、结果类型不对（校验规则、`if`、`switch` 分支、`catch` 的 `when` 必须为 bool）都在保存时报错。
- 约束、`editableWhen` 等表达式中跨对象取值（`ref`、`parent`、`children`、`line`）只能读一层。
- 流程中的 `event` 只在事件触发的流程（有 `schedule.on`）里存在；`event.data.record.<字段>` 按订阅的事件与对象核对（见 [流程与审批](workflows-approvals.md#18-保存时的检查)）。
- 表达式的诊断带出错的行列（整份 DSL 中的 `line` / `column` 与资源内的 `resourceLine`）。候选列表 `allowed`、`suggestion` 与 `fix` 只出现在视图、表单、权限等处直接写字段名、角色名、对象名的引用错误上，表达式内的错误不带（诊断字段见 [DSL 入门](dsl-basics.md#413-诊断里有什么)）。

表达式过了检查，运行时仍可能因数据求值出错，例如访问值为空的字段（见第 2 节）或超出运行时成本上限，按第 5 节处理。
