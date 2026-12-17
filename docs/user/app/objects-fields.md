# 对象与字段

规格依据：第 5.5 节（`Object`）、第 7 章（查询、写入、计算）。

## 1. 完整示例

```yaml
apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: opportunity
  title: 商机
  description: 一次潜在的销售机会，从线索确认到赢单或输单
spec:
  titleField: name                 # 必须：记录的显示名取自哪个字段
  schema:
    $schema: https://json-schema.org/draft/2020-12/schema
    type: object
    required: [name, customer]
    properties:
      name:
        type: string
        title: 商机名称
        maxLength: 200
      customer:
        type: string
        format: uuid
        title: 客户
        x-zeokeel-ref:
          object: customer
          onDelete: restrict       # restrict | setNull | cascade
      amount:
        type: string
        title: 预计金额
        x-zeokeel-type: money
        x-zeokeel-precision: 18
        x-zeokeel-scale: 2
      discount:
        type: number
        title: 折扣
        minimum: 0
        maximum: 1
        x-zeokeel-type: percent
      stage:
        type: string
        title: 阶段
        oneOf:
          - {const: lead, title: 线索}
          - {const: quoting, title: 报价}
          - {const: won, title: 赢单}
          - {const: lost, title: 输单}
      lines_total:
        type: string
        title: 明细合计
        readOnly: true
        x-zeokeel-type: money
        x-zeokeel-scale: 2
        x-zeokeel-rollup: {relation: lines, aggregate: sum, field: subtotal}
      total:
        type: string
        title: 成交金额
        readOnly: true
        x-zeokeel-type: money
        x-zeokeel-scale: 2
        x-zeokeel-formula: "self.lines_total * (1.0 - (has(self.discount) ? self.discount : 0.0))"
  relations:                       # 反向关系（一对多），不产生列
    lines:
      object: opportunity_line
      field: opportunity           # 对方对象中指向本对象的 ref 字段
      title: 商机明细
  stateMachine: {}                 # 见 "状态机"
  indexes:
    - fields: [customer, stage]
    - fields: [name]
      unique: true
  search:
    fields: [name]                 # P1：参与全文检索
  capabilities:
    disabled: [bulk_delete]        # 不生成的能力
  mcp:
    tier: extended                 # core | extended | hidden
    descriptions:
      query: 查询商机。按阶段筛选时使用 stage 字段
```

字段就是 `spec.schema.properties` 中的一个属性。保存草稿后每个字段会获得稳定 ID `x-zeokeel-id`（`fld_` 前缀），改名时保持它不变。

## 2. 字段类型

`x-zeokeel-type` 是逻辑类型，决定存储、界面控件和 JSON 表示（第 5.5.4 节）：

| `x-zeokeel-type` | JSON Schema 写法 | JSON 中的值 | 默认控件 |
|---|---|---|---|
| `text` | `string` | 字符串 | 单行输入 |
| `longtext` | `string` | 字符串 | 多行输入 |
| `richtext` | `string` | HTML（服务端清洗） | 富文本编辑器 |
| `integer` | `integer` | 数字 | 数字输入 |
| `decimal` | `string` | 十进制字符串 `"123.45"` | 数字输入 |
| `money` | `string` | 十进制字符串；默认精度 (18,2) | 金额输入 |
| `percent` | `number` | 0–1 的小数 | 百分比输入 |
| `boolean` | `boolean` | true / false | 开关 |
| `date` | `string` + `format: date` | `YYYY-MM-DD` | 日期选择 |
| `datetime` | `string` + `format: date-time` | RFC 3339 | 日期时间选择 |
| `time` | `string` + `format: time` | `HH:MM:SS`（24 小时制） | 时间选择 |
| `enum` | `string` + `oneOf` | 选项值 | 下拉 |
| `multienum` | `array`（元素为枚举） | 字符串数组 | 多选 |
| `user` | `string` + `format: uuid` | 用户 ID | 人员选择 |
| `multiuser` | `array`（元素为 uuid） | 用户 ID 数组 | 人员多选 |
| `department` | `string` + `format: uuid` | 部门 ID | 部门选择 |
| `ref` | `string` + `format: uuid` + `x-zeokeel-ref` | 记录 ID | 记录选择 |
| `multiref` | `array`（元素为 uuid） | 记录 ID 数组 | 记录多选 |
| `file` | `string` + `format: uuid` | 文件 ID | 上传 |
| `multifile` | `array`（元素为 uuid） | 文件 ID 数组 | 多文件上传 |
| `email` | `string` + `format: email` | 字符串 | 邮箱输入 |
| `phone` | `string` | 字符串 | 电话输入 |
| `url` | `string` + `format: uri` | 字符串 | 链接输入 |
| `json` | `object` | JSON | JSON 编辑器 |
| `autonumber` | `string` + `readOnly: true` | 字符串 | 只读 |

**省略 `x-zeokeel-type` 时的推断：** `string` → `text`；`string` + `date` / `date-time` / `time` / `email` / `uri` → 对应类型；`string` + `uuid` + `x-zeokeel-ref` → `ref`；`string` + `oneOf` / `enum` → `enum`；`integer` → `integer`；`number` → `decimal(18,6)`；`boolean` → `boolean`；`object` → `json`。以下情况**无法推断，必须写明**：`string` + `uuid` 且没有 `x-zeokeel-ref`（`user` / `department` / `file`）；任何 `array`。

**金额精度：** decimal 和 money 在 CEL 中是 double。公式结果写回时按字段小数位做银行家舍入；需要精确计算的金额应当用汇总（rollup，在数据库中用 numeric 计算），而不是公式（第 5.5.4 节）。

## 3. 允许的 JSON Schema 关键字

| 关键字 | 用途 |
|---|---|
| `type`、`title` | 必须给出 |
| `description`、`examples` | 进入 MCP 工具描述 |
| `format` | `date`、`date-time`、`time`、`uuid`、`email`、`uri`；前后端都做断言校验 |
| `enum` / `oneOf` + `const` + `title` | 枚举；需要显示名时用 `oneOf` 形式 |
| `minLength` `maxLength` `pattern` | 字符串约束（`pattern` 必须同时能被 RE2 编译） |
| `minimum` `maximum` `exclusiveMinimum` `exclusiveMaximum` `multipleOf` | 数值约束 |
| `minItems` `maxItems` `uniqueItems` `items` | 数组约束 |
| `default` | 默认值（常量），新建记录时使用，新增字段时用于回填存量数据 |
| `readOnly` | 计算字段、汇总字段、自动编号必须为 `true` |
| `required`（对象级） | 无条件必填 |

**禁止使用：** `$ref`、`$dynamicRef`、`if/then/else`、`dependentSchemas`、`patternProperties`、`additionalProperties`。条件逻辑一律用 CEL 规则表达（第 5.5.2 节）。

**系统列** `id`、`created_at`、`created_by`、`updated_at`、`updated_by`、`owner_id`、`row_version`、`deleted_at`、`deleted_by` 由平台自动提供，**不要**在 `properties` 中声明，但可以在 CEL、视图、过滤、排序中按名引用。

## 4. 平台扩展关键字

| 关键字 | 说明 |
|---|---|
| `x-zeokeel-type` | 逻辑类型，见第 2 节 |
| `x-zeokeel-precision` / `x-zeokeel-scale` | decimal、money 的精度和小数位 |
| `x-zeokeel-ref` | 引用：`object`、`app`（跨应用，P1）、`onDelete`（`restrict` 默认 / `setNull` / `cascade`） |
| `x-zeokeel-file` | 附件约束：`accept`（MIME 列表）、`maxSize`（如 `20MiB`）；`multifile` 另有 `maxCount`（默认 20） |
| `x-zeokeel-formula` | 同行计算公式（CEL），字段必须 `readOnly: true` |
| `x-zeokeel-rollup` | 跨对象汇总，见第 6 节 |
| `x-zeokeel-autonumber` | 自动编号，见第 7 节 |
| `x-zeokeel-sensitive` | 敏感字段：读取时写字段级审计；BI 视图默认排除；变更历史中掩码 |
| `x-zeokeel-db` | `notNull: true`：数据库层强制非空（给已有对象新增该字段时必须同时给出 `default`） |
| `x-zeokeel-validations` | 字段级 CEL 规则，见 [校验规则与 CEL](validation-cel.md) |
| `x-zeokeel-ui` | 界面提示：`widget`（覆盖默认控件）、`placeholder`、`help` |

（第 5.5.3 节）

## 5. 关联

- **引用（多对一）：** `ref` 字段 + `x-zeokeel-ref.object`。同应用引用会建外键和索引。
- **反向关系（一对多）：** 在被引用的对象上声明 `spec.relations`，不产生列，供详情页关联列表与汇总使用。
- **多对多：** `multiref` 字段（平台自动建中间表）。
- **跨应用引用（P1）：** `x-zeokeel-ref.app` 指定目标应用。不建外键、不能写 `onDelete`；展开时以当前用户身份调用目标应用的 `get`，无权读取时为 `null`。

**删除被引用的记录时**（第 7.8 节）：

| `onDelete` | 行为 |
|---|---|
| `restrict`（默认） | 存在未删除的子记录时拒绝，返回子对象和数量 |
| `setNull` | 子记录的该字段置空 |
| `cascade` | 子记录一并软删除（最多 1000 条，超过则拒绝并提示使用批量删除） |

## 6. 计算字段

### 6.1 公式（`x-zeokeel-formula`）

同一记录内计算，CEL 表达式，`self` 为当前记录。写入时计算；求值出错时字段写 NULL 并返回警告。表单中实时预览结果。

### 6.2 汇总（`x-zeokeel-rollup`）

| 键 | 必须 | 说明 |
|---|---|---|
| `relation` | 是 | `spec.relations` 中的反向关系名 |
| `aggregate` | 是 | `count` / `sum` / `min` / `max` / `avg` |
| `field` | `count` 以外必须 | 子对象中被汇总的字段 |
| `filter` | 否 | 子记录过滤条件（CEL 可翻译子集），变量为 `child` |

- 在系统上下文中计算，不受当前用户行级权限影响；软删除的子记录不计入。
- `count`、`sum` 无子记录时为 0；`min`、`max`、`avg` 无子记录时为空。
- 汇总可以嵌套，最多 3 层。表单中汇总字段显示 "保存后计算"。

（第 5.5.6 节）

新增或修改计算字段后，存量数据在发布后由后台回填；回填期间该字段在列表中显示 "计算中"，不能按它筛选、排序、聚合（第 6.11 节）。

## 7. 自动编号

```yaml
code:
  type: string
  title: 申请编号
  readOnly: true
  x-zeokeel-type: autonumber
  x-zeokeel-autonumber:
    format: LV-{yyyy}{mm}-{seq:5}
    reset: monthly               # never（默认）| yearly | monthly
```

- 占位符只允许 `{yyyy}` `{yy}` `{mm}` `{dd}` `{seq:N}`，必须恰好一个 `{seq:N}`（1 ≤ N ≤ 12）。
- `reset: yearly` 时必须含 `{yyyy}` 或 `{yy}`；`reset: monthly` 时还必须含 `{mm}`。
- 事务回滚时号码回收，不会出现空号。

（第 5.5.3、7.10 节）

## 8. 索引

```yaml
indexes:
  - fields: [customer, stage]     # 顺序有意义
  - fields: [name]
    unique: true                  # 唯一索引只对未删除的记录生效
```

- `ref` 字段自动建索引，无需声明。
- 列表排序要求以该字段为首列的索引存在；没有索引的字段只能在对象估算行数 ≤ 10000 时排序（第 7.2.2 节）。
- 新增唯一索引前会预检重复值，有重复时阻止发布并列出样例（第 6.6.4 节）。

## 9. 对象级其他键

| 键 | 说明 |
|---|---|
| `titleField` | 记录显示名字段，必须 |
| `relations` | 反向关系 |
| `search.fields` | 参与全文检索的字段（P1） |
| `capabilities.disabled` | 不生成的能力，**界面和 MCP 都没有**：`create` `update` `assign` `delete` `restore` `history` `share` `unshare` `shares` `bulk_update` `bulk_transition` `bulk_delete` `import` `export` `aggregate`。`query`、`get` 不能禁用；`share`、`unshare`、`shares` 必须同时禁用或同时保留 |
| `mcp.tier` | `core` / `extended`（默认）/ `hidden`。`hidden` 表示该对象的全部能力只在界面可用，发布时记入审计 |
| `mcp.descriptions` | 覆盖生成能力的描述，键为生成动词或流转名 |
| `mcp.names` | 覆盖生成的 MCP 工具名（名称过长或冲突时必须提供） |
| `history` | 是否记录字段级变更历史，默认继承应用设置 |
| `bi.includeSensitive` | P1：在 BI 视图中仍包含的敏感字段 |

注意区分：`capabilities.disabled` 是 "不存在"；`mcp.tier: hidden` 是 "存在但只在界面"（第 5.5.9 节）。

## 10. 每个对象自动生成的能力

发布后，每个对象自动获得以下能力（第 10.4.1 节），界面按钮与 MCP 工具都来自它们：`query`、`get`、`aggregate`、`create`、`update`、每个流转、每个对象级动作、`assign`、`delete`、`restore`、`history`、`share`、`unshare`、`shares`、批量（P1）、导入导出（P1）。完整列表见 [能力清单](../dev/capabilities.md#1-每个对象生成的能力)。

因此流转名、对象级动作名不能使用这些生成动词；对象名与应用级动作名不能使用 `file` `approval` `job` `catalog` 等领域保留名（第 00 章 "保留名"）。
