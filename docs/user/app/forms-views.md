# 表单、视图与导航

规格依据：第 5.10–5.12 节、第 12 章。

界面全部由 DSL 渲染：没有定义 `Form` / `View` 的对象由平台自动生成，需要时再覆盖（第 12.1 节）。字段权限在渲染时自动生效，`Form` 与 `View` 中不需要重复写权限。

## 1. 表单（`Form`）

采用 JSON Forms UI Schema。

```yaml
apiVersion: zeokeel.com/v1
kind: Form
metadata:
  name: opportunity_default
  title: 商机表单
spec:
  object: opportunity
  purpose: [create, edit]       # create | edit | view
  uischema:
    type: VerticalLayout
    elements:
      - type: Group
        label: 基本信息
        elements:
          - {type: Control, scope: "#/properties/name"}
          - {type: Control, scope: "#/properties/customer"}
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

| 项目 | 支持的值 |
|---|---|
| 布局元素 | `VerticalLayout`、`HorizontalLayout`、`Group`、`Categorization` + `Category`（标签页）、`Control`、`Label` |
| 规则效果 | `SHOW`、`HIDE`、`ENABLE`、`DISABLE`、`READONLY`、`WRITABLE` |
| 条件 | JSON Forms 标准的 Schema 条件，`AND` / `OR` 组合；平台扩展 `{type: x-zeokeel-cel, expression: "<CEL>"}`（可用 `self`、`user`） |

注意：

- 字段可能为空时，Schema 条件应设置 `failWhenUndefined: true`，否则字段为空时条件成立。
- `x-zeokeel-cel` 条件求值出错视为 `false`。表单条件只影响显示，**不是权限控制**。
- 不定义 `Form` 时，平台按字段顺序为每个非只读字段生成一个控件。
- 不可读的字段不渲染，只读字段渲染为禁用状态。

（第 5.10 节）

## 2. 视图（`View`）

```yaml
apiVersion: zeokeel.com/v1
kind: View
metadata:
  name: opportunity_pipeline
  title: 商机看板
spec:
  object: opportunity
  type: kanban                  # table | kanban | calendar | dashboard | detail
  kanban:
    groupBy: stage
    card: [name, total, owner_id]
  filter:                       # 默认过滤，结构同查询能力的 filter
    and:
      - {field: stage, op: nin, value: [won, lost]}
  sort:
    - {field: updated_at, dir: desc}
  actions: [win, lose]          # 视图上显示的流转和动作按钮
```

专属配置放在与 `type` 同名的键下，只能出现与 `type` 对应的那一个：

| `type` | 配置键 | 说明 |
|---|---|---|
| `table` | `columns`（字段列表，可带 `width`）、`pageSize`（默认 50，上限 200）、`quickFilters` | 列表 |
| `kanban` | `groupBy`（必须是 enum 字段）、`card` | 看板；拖动卡片 = 执行对应流转 |
| `calendar` | `startField`、`endField`、`titleField` | 日历（月 / 周 / 日） |
| `dashboard` | `widgets[]`：`{type: metric \| bar \| line \| pie \| table, title, aggregate}` | 仪表盘（P1），每个组件调用一次聚合 |
| `detail` | `sections[]`：`{type: fields \| related \| history \| files \| approvals \| comments, ...}` | 详情页 |

列表示例（摘自内置 CRM 模板）：

```yaml
spec:
  object: opportunity
  type: table
  table:
    columns:
      - code
      - {field: name, width: 240}
      - customer
      - stage
      - total
      - owner_id
    quickFilters: [stage, customer, owner_id]
  sort:
    - {field: expected_close_date, dir: asc}
  actions: [qualify, quote, negotiate, win, lose]
```

详情示例：

```yaml
spec:
  object: customer
  type: detail
  detail:
    sections:
      - {type: fields, title: 基本信息, fields: [code, name, level, owner_id]}
      - {type: related, title: 联系人, relation: contacts}
      - {type: history}
      - {type: files}
```

- 没有定义时，平台为每个对象自动生成 `table`（前 8 个字段）和 `detail`（全部字段 + 所有反向关系 + 历史 + 附件 + 审批记录）。
- 视图引用的字段运行时仍按当前用户的字段权限处理；引用不可读字段的过滤与排序被拒绝（第 5.11 节）。
- `filter` 语法见 [HTTP 接口：查询](../dev/http-api.md#3-查询与聚合)。
- 保存时检查视图过滤值（`eq` / `ne` / `in` / `nin` 的值按字段类型与枚举检查，`$me` 等占位符除外）与仪表盘单对象部件 `aggregate` 的分组与指标字段，写错会直接报出，见 [DSL 基础：过了检查能保证什么](dsl-basics.md#412-过了检查能保证什么)。

## 3. 导航（`Navigation`）

```yaml
apiVersion: zeokeel.com/v1
kind: Navigation
metadata:
  name: main
  title: 主菜单
spec:
  items:
    - title: 销售
      icon: trophy
      children:
        - {view: opportunity_pipeline}
        - {object: customer}           # 打开该对象的默认列表
    - title: 我的待办
      builtin: my_tasks                # my_tasks | my_approvals | notifications
```

菜单项按当前用户权限过滤：无读权限的对象和视图不显示（第 5.12 节）。应用首页是导航的第一项（第 12.2 节）。

## 4. 保存的视图（P1）

用户可以在表格视图上保存个人的筛选、排序、列设置，每人每对象最多 50 个，可设为默认（第 12.9 节）。保存的视图不扩大任何权限；引用的字段被删除或不可读时，加载时忽略该项并提示 "部分条件已失效"。
