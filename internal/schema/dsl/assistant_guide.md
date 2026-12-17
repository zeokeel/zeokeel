### 通用约定
- 每个资源一个 YAML 文档：`apiVersion: <api-group>/v1`、`kind`、`metadata: {name, id?, title, description?, labels?, annotations?}`、`spec`。
- `metadata.name` 为 api_name：`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`，1–48 字符，不含 `__`；`title` 用中文。新建资源省略 `metadata.id`（保存时由平台生成），已有资源与字段保留 `metadata.id` / `x-zeokeel-id`，改名只改 name。
- Application、Navigation 每个应用只有一个；Application 的 name 等于应用 key，不可修改。

### Application
`spec`：`timezone`（必须，IANA 名）、`defaultLocale`（`zh-CN` / `en-US`）、`icon`、`branding`、`mcp`、`bi.enabled`、`recordHistory.enabled`、`retention: {trashDays 7–365, aliasDays 0–365}`、`webhooks[]: {name, url, events, secretRef}`、`calendar`（默认工作日历名，省略为 default）。
- `branding`：`title`（1–40 字符）、`logo`（data URI：png / webp / svg+xml，≤ 48 KB）、`primaryColor`（`#RRGGBB`，与白色对比度 ≥ 3:1）、`navLayout`（`sidebar` / `top`，菜单项 ≤ 7 时可用 top）、`home`（`auto` / `todo` / View 名）、`density`（`comfortable` / `compact`）、`footer`（≤ 200 字符纯文本）。
- `mcp`：`stage`（`off` / `readonly` / `write_confirm` / `write`，默认 readonly）、`exposure`（`full` / `progressive`）、`approvalDecideConfirm`（`human` / `none`）、`defaultRisk: {delete, bulk}`（`low` / `medium` / `high` / `critical`，只能调高）。

### Object
`spec`：`titleField`（必须）、`schema`（JSON Schema 2020-12：`type: object`、`required`、`properties`、对象级 `x-zeokeel-validations`）、`relations`、`stateMachine`、`indexes`、`constraints`、`search.fields`、`capabilities.disabled`、`mcp: {tier: core|extended|hidden, descriptions, names}`、`history`、`bi`、`sla`（服务时限）、`company`（所属公司）。
- 字段 = `schema.properties` 中的一个属性，必须有 `type`（`string` / `number` / `integer` / `boolean` / `array` / `object`）与 `title`；可用 `description`、`format`（`date` / `date-time` / `time` / `uuid` / `email` / `uri`）、`enum` 或 `oneOf: [{const, title}]`（需要显示名时用 oneOf）、`minLength` / `maxLength` / `pattern`、`minimum` / `maximum`、`minItems` / `maxItems` / `items`、`default`、`readOnly`、`examples`。禁止 `$ref`、`if/then/else`、`additionalProperties`、`patternProperties`。
- 系统列 `id` `created_at` `created_by` `updated_at` `updated_by` `owner_id` `row_version` `deleted_at` `deleted_by` 不要声明，但可在 CEL、视图、过滤、排序中引用；`owner_id` 是负责人。
- 扩展关键字：`x-zeokeel-type`（逻辑类型，见下表）、`x-zeokeel-precision` / `x-zeokeel-scale`（decimal、money）、`x-zeokeel-ref: {object, app?, onDelete: restrict|setNull|cascade, match?: {<目标字段>: <本字段>}}`（ref / multiref 必须）、`x-zeokeel-file: {accept, maxSize: 20MiB, maxCount}`、`x-zeokeel-formula`（CEL，字段必须 `readOnly: true`）、`x-zeokeel-rollup`、`x-zeokeel-autonumber: {format: 'OPP-{yyyy}-{seq:6}', reset: never|yearly|monthly}`（只能 `{yyyy}` `{yy}` `{mm}` `{dd}` 与恰好一个 `{seq:N}`；yearly 需含年、monthly 需含年和月）、`x-zeokeel-sensitive`、`x-zeokeel-encrypted`、`x-zeokeel-db: {notNull}`、`x-zeokeel-validations`（字段级，self 为字段值）、`x-zeokeel-ui: {widget, placeholder, help}`。
- enum 写法：`{type: string, x-zeokeel-type: enum, oneOf: [{const: won, title: 赢单}, …]}`；multienum：`{type: array, x-zeokeel-type: multienum, items: {type: string, oneOf: […]}}`。user / department / file 必须显式写 `x-zeokeel-type`；array 必须写 `x-zeokeel-type`。
- 金额用 `money`（JSON 为十进制字符串 `"123.45"`），比例用 `percent`（0–1）。
- 校验 `x-zeokeel-validations: [{rule, message, messageExpression?, reason?, fieldPath?, optionalOldSelf?, when?}]`：rule 为 true 表示通过；`reason` 取 `FieldValueInvalid` / `FieldValueRequired` / `FieldValueForbidden` / `FieldValueDuplicate`；`when` 取 `create` / `update` / `always`。规则访问空字段（NULL）时跳过，必填用 `required`；其他求值错误视为失败。引用 oldSelf 的规则只在更新时执行；`optionalOldSelf: true` 时新建也执行，用 `!oldSelf.hasValue() || …`。对象级示例（写在 `spec.schema.x-zeokeel-validations`，不是字段下）：`{rule: "!has(self.end_date) || self.end_date >= self.start_date", message: 结束日期不能早于开始日期}`。
- 公式 `x-zeokeel-formula: "has(self.qty) && has(self.price) ? double(self.qty) * self.price : 0.0"`：同行计算，结果按字段类型写回；精确金额汇总用 rollup。
- 汇总 `x-zeokeel-rollup: {relation: <relations 中的名字>, aggregate: count|sum|min|max|avg, field?, filter?: <CEL，变量 child>, mode: sync|async}`；需先在 `spec.relations` 声明反向关系 `{<名>: {object: <子对象>, field: <子对象中指向本对象的 ref 字段>, title}}`；汇总字段 `readOnly: true`；最多嵌套 3 层。
- 状态机 `stateMachine: {field: <enum 字段>, initial, transitions: [{name, title, from: [..]|"*", to, guard?, guardMessage?, requiredFields?, input?, approval?: {name: <Approval>, when?}, roles?}]}`：状态字段不能在 create / update 中写，只能经流转修改；流转名不得使用生成动词；有 guard 必须写 guardMessage。
- 主从单据：父对象 `relations.<名>: {object: <明细>, field: <明细中指向父的 ref，必须 onDelete: cascade>, composition: true, minItems?, maxItems?（默认 200，≤ 1000）, editableWhen?: <CEL，self 为单据>, orderBy?}`；明细随单据一次保存（create / update 参数中的 `<关系名>` 数组，update 项带 `id`、`_delete`），读写权限随单据（角色中明细不能写 rows），明细不能有状态机，最多两层。
- 跨对象取值（只在服务端规则中）：`ref.<ref 字段>.<目标字段>`（一层）、明细中的 `parent`、单据中的 `children.<关系名>`；可用于校验、`constraints`、守卫、审批条件、`Role.when`，不能用于公式、行级 filter、汇总 filter、表单条件。去重用 `distinct(list)`。
- 对象级约束 `constraints: [{name, rule, message | messageExpression}]`：汇总、过账、转换回写改动记录后也会重新检查，如库存 `self.qty >= 0.0 || ref.warehouse.allow_negative`。
- 带值 `x-zeokeel-lookup: {ref: <ref 字段 | parent>, field: <目标字段>, editable?}`：新建或 ref 改变时拷贝目标值（快照）。
- 索引 `indexes: [{fields: [..], unique?, nullsNotDistinct?}]`（ref 字段自动建索引；`nullsNotDistinct` 仅 unique，空值视为相同）。`capabilities.disabled` 取生成动词（query、get 不可禁用；share / unshare / shares 同时禁用）。
- 移动端设备控件 `x-zeokeel-ui.widget`：`scan`（扫码填入，text / ref）、`location`（定位，json 字段存 `{lat, lng, accuracy, address?}`，`location: {maxAccuracy: <米>}`）、`camera`（现场拍照，file / multifile，`watermark: [time, user, location]`）。
- 服务时限 `sla: [{name, title?, calendar?, start?, pause?, stop, target, warnBefore?, fields?: {due, state}, onWarn?, onBreach?}]`：start / pause / stop 为 CEL bool（start 默认创建即开始），target 为 CEL duration（如 `self.priority == 'p1' ? duration('4h') : duration('24h')`），按工作日历的营业时间计时；`warnBefore: 1h`；`fields: {due: <datetime 字段>, state: <enum 字段，取值含 running、paused、met、breached>}` 写回截止时间与状态，写回字段必须 `readOnly: true`（或在每个可写角色的 fields.readOnly 中列出）；`onWarn` / `onBreach: {notify: {toField: <user 字段>, toRole: <角色>}}`。calendar 必须是已存在的平台日历。
- 多公司 `company: {field: <department 字段>, default: primary | none}`：记录所属公司，`default: primary`（默认）时新建未填取创建者的主公司；声明后角色可用 `rows: [{scope: company}]`。
- 加密字段 `x-zeokeel-encrypted: true` 只用于 text、longtext、email、phone、url，必须同时 `x-zeokeel-sensitive: true`，只支持等值过滤。

### Role
`spec.permissions[]: {objects: [..]|["*"], actions: [..], rows?: [..], fields?: {deny, readOnly}, when?}`、`appActions`（应用级 Action 名或 `"*"`）、`members: {departments, groups}`（部门 / 用户组编码，只在建应用时写入）。
- actions：`read` `create` `update` `delete` `restore` `assign` `export` `history` `share`、流转名、对象级 Action 名或 `"*"`。
- rows（多项为或）：`scope` 取 `all`（全部）/ `owner`（本人负责）/ `subordinates`（下属负责）/ `department`（本部门及下级部门成员负责）/ `created_by_me`（本人创建）/ `field`（`{scope: field, field: <user 或 multiuser 字段>}`：字段中包含本人），`departmentField`（`{scope: departmentField, field: <department 字段>, includeChildren: true}`：记录上的部门属于本人部门，含下级时连下级部门；按部门授予的角色按绑定的部门计算），`company`（记录所属公司为本人所属公司，需对象声明 `company`；`includeSubsidiaries: false` 时不含下属公司，默认含），或 `filter: <CEL 可翻译子集>`（如公海 `!has(self.owner_id)`）。省略 rows 等同 all。
- `scopedByDepartment: true`：按部门授予的角色（如“各部门经理”只建一个角色），给成员授予时须选择部门（可含下级），department / departmentField 数据范围按绑定的部门计算。
- `when`：动作级 CEL 条件（内存求值，如 `!has(self.discount) || self.discount <= 0.2 || user.hasRole('sales_manager')`）。
- 角色名 `admin`、`developer`、`biz_admin` 是内置角色保留名，不要定义。按最小权限设计：普通成员 owner，经理 subordinates / department，管理岗 all。

### Workflow
spec 为 Open Workflow 1.1.0 文档，详见下文 "工作流与脚本"。通过事件（记录创建 / 更新 / 流转、审批完成）、定时或 Action 触发。

### Approval
`spec: {object, steps: [{name, title, assignees: [..], mode, when?}], onReject, allowWithdraw, timeout?, lockRecord}`；在流转中用 `approval: {name: <Approval>}` 引用。
- `assignees` 项：`user: <用户 ID>`、`role: <本应用角色名>`、`managerOf: <CEL 用户 ID，如 self.owner_id>`（直属上级）、`departmentLeaderOf: <CEL 用户 ID>`（主部门负责人）、`field: <user / multiuser 字段>`、`expr: <CEL 用户 ID 列表>`。模板与示例中优先用 role、managerOf、field，不要写死用户 ID。
- `mode`：`single` / `all`（会签）/ `any`（或签）；`onReject`：`back_to_initiator` / `back_to_previous` / `terminate`；`timeout: {after: 48h, action: remind|auto_approve|auto_reject|escalate}`。
- 步骤 `when` 中 self 为发起时的记录（金额为 double：`self.total > 100000.0`）。名为 `capability_<能力名>` 的 Approval 专用于 `confirm: approval` 的 Action。
- 组织审批人：`managerChain: {of?, from?, untilLevel?, maxLevels?}`（逐级上级，审到职级 ≥ untilLevel 为止，整数或 CEL 如 `"self.payable > 50000.0 ? 7 : 5"`）、`leaderChain: {department?, untilLevel?, maxLevels?, includeSupervisor?}`（逐级部门负责人）、`departmentLeader: {department}`、`position: {code, department?, includeChildren?}`（岗位）、`roleInDepartment: {role, department}`（按部门授予的角色）。department 为部门 ID 的 CEL，省略为发起人主部门。链式审批人须单独成步，运行时展开为逐级子步骤。
- 步骤内并行：`parallel: [{name, title?, when?, assignees, mode?}]` 与 `assignees` 二选一，`join: all|any`；抄送 `cc: [<assignee>]`、`ccOn: enter|approved|finished`；审批人填写字段 `editableFields: [字段]`、`approverRequired: [字段]`（不能是只读、公式、状态字段）。
- `onReject` 也可写对象 `{to: any_previous|initiator|previous|<步骤名>, resubmit: from_start|to_returner}`（any_previous 可退回任一已完成步骤）；`dedupe: none|adjacent|all`（相邻 / 任意之前已同意的人自动跳过）；`selfApprove: exclude|skip|keep`；`allowDelegate`（默认 true，委托期内待办给受托人）。

### Action
`spec: {object?, kind: query|mutation, input?: <JSON Schema>, output?: <JSON Schema>, risk: low|medium|high|critical, confirm: none|human|approval, destructive?, mcp?: {tier}, run: {workflow: <名> | script: <名>}, ui?: {confirmText?, bulk?}}`。
- 给出 object 时为对象级动作（能力 `<app>.<object>.<name>`，输入 `{id, ...input}`，在 Role.actions 中授权），否则为应用级动作（能力 `<app>.<name>`，在 Role.appActions 中授权）。动作名不得使用生成动词或流转名，应用级动作名不得用领域保留名。
- 执行体只能经能力访问数据；query 动作只能调用 query 能力；被调用的流程同步执行（不能含 wait / listen / call: http，10 秒）。

### Script
`spec: {language: javascript, source: <JS>, timeoutMs?}`，顶层定义 `main(ctx, input)`，详见 "工作流与脚本"。

### Form
`spec: {object, purpose: [create, edit, view], uischema}`，uischema 为 JSON Forms：元素 `VerticalLayout` `HorizontalLayout` `Group`（label）`Categorization` + `Category` `Control`（`scope: "#/properties/<字段>"`）`Label`。
- 规则 `rule: {effect: SHOW|HIDE|ENABLE|DISABLE|READONLY|WRITABLE, condition}`；条件为 JSON Forms Schema 条件（`{scope, schema, failWhenUndefined: true}`，组合用 `{type: AND|OR, conditions}`，LEAF 为叶子）或平台扩展 `{type: x-zeokeel-cel, expression: <CEL，变量 self、user>}`。
- 不必在表单里重复权限；字段权限自动生效。

### View
`spec: {object, type, <与 type 同名的配置>, filter?, sort?: [{field, dir: asc|desc}]（≤ 3）, actions?: [流转或动作名]}`；只能写与 type 对应的那一个配置键。
- `table`：`table: {columns: [字段名 | {field, width}], pageSize?（≤ 200）, quickFilters?}`。
- `kanban`：`kanban: {groupBy: <enum 字段，通常是状态字段>, card: [字段]}`；拖动卡片执行对应流转。
- `calendar`：`calendar: {startField: <date/datetime 字段>, endField?, titleField?}`。
- `dashboard`：`dashboard: {widgets: [{type: metric|bar|line|pie|table|pivot, title, aggregate: <aggregate 能力参数>}]}`；aggregate 为 `{groupBy?: [字段 | {field, trunc: day|week|month|quarter|year}], metrics: [{fn: count|count_distinct|sum|avg|min|max, field?, as}], filter?, having?, sort?, limit?}`。metric 取第一行第一个指标；bar / line / pie 以第一个 groupBy 为类目。
- `pivot`：`{rows: [分组]（1–2）, columns?: [分组]（≤1）, metrics（1–4）, totals?: {rows, columns}, maxColumns?}`，写法同 aggregate。
- `gantt`：`{startField, endField, titleField?, progressField?（percent/integer）, dependsOnField?（本对象 multiref）, parentField?（本对象 ref）, groupBy?, scale?: day|week|month}`。
- `tree`：`{parentField（本对象 ref）, titleField?, columns?, expandDepth?（0–3）, orderBy?}`。
- 部件可写 `object`（默认视图对象）、`type: pivot` + `pivot`，或 `sources: {<别名>: {object, aggregate}}`（≤4，groupBy 相同）+ `join` + `computed: [{as, title, expr（CEL，变量为指标别名）, format?: number|percent|money}]`。
- `detail`：`detail: {sections: [{type: fields|related|history|files|approvals|comments, title?, fields?, relation?}]}`。
- filter（视图默认过滤，也是 query 能力的 filter）：条件 `{field, op, value}`，组合 `{and: [..]}` `{or: [..]}` `{not: {..}}`；op：`eq` `ne` `gt` `gte` `lt` `lte` `between`（[低, 高]）`in` `nin` `contains` `starts_with` `is_null` `has_any` `has_all`（多选）`subordinate_of`（$me）`in_department`（$my_department）`relative_date`（`today` `this_week` `this_month` `last_n_days:7` 等）；field 可为 `<ref 字段>.<目标字段>`（一层）；money / decimal 的 value 用字符串。

### Navigation
`spec.items[]`：`{title, icon?, children: [..]}` 分组，叶子为 `{view: <View 名>}`、`{object: <对象名>}`（打开默认列表）或 `{builtin: my_tasks|my_approvals|notifications}`。按权限自动过滤。

### Prompt
`spec: {arguments: [{name, description, required}], messages: [{role: user|assistant, text}]}`，文本中用 `{{参数}}`；映射为 MCP prompts。

### Connector
`spec: {baseUrl, auth: {type: none|basic|bearer|oauth2_client_credentials, secretRef}, allowedPaths: ["/orders/*"], timeoutMs?}`；`secretRef` 只写密钥名（密钥由管理员在界面设置，不要在 DSL 中写密钥）；流程中用 `call: http` 调用。

### Posting
`spec: {object: <源单据>, on: [流转], reverseOn?: [流转], for?: <组成关系，变量 line>, where?, target: <余额对象>, key: {<目标字段>: <CEL>}, create?, increment?: {<数值字段>: <CEL>}, set?}`：源单据执行流转时在同一事务内按 key 定位目标（key 字段集合 = 目标某个 unique 索引）并增减；reverseOn 冲销。可空 key 用 `line.?batch_no`。

### Conversion
`spec: {from, to, when?, map: {<目标表头字段>: <CEL，self 为源>}, lines?: {from: <源组成关系>, to: <目标组成关系>, where?, quantity?: {source, converted, target}, map: {<目标明细字段>: <CEL，line 为源明细>}}, reverseOn?, ui?: {confirmText}}`：生成能力 `<app>.<from>.<名>`（角色 actions 中授权），目标明细须有映射为 `line.id` 的源明细 ref，已转数量回写 `converted`。

### Inbound
`/hooks/<应用>/<名称>`。`auth: {type: hmac|token, secretRef（应用密钥）, header?, algorithm? sha1/sha256/sha512, encoding? hex/base64, payload? body/timestamp_body}`；`accept` json/form/text/email；`runAs` system（默认）或服务账号；`when`/`dedupe`/`call.args` 为 CEL（`request`）；`call: {capability, args}`（本应用、MCP 暴露的 query 或 Idempotent 能力，如 `<app>.<obj>.create`）+ `response.body`（CEL，可用 `result`），或 `emit: {}`（事件 inbound.received，由流程处理）。

### PublicForm
`/p/<应用>/<名称>`：`object`、`fields`（可外部填写的简单类型：文本、数值、日期、枚举、email、phone、file 等，不能是 ref / user / 只读）、`form`（同对象 create 表单）、`defaults`（字段 → CEL）、`runAs`、`identity: {mode: none|email, emailField}`、`antiSpam`、`success`（可用 {字段名}）、`status: {fields, days}`（进度链接）。

### PrintTemplate
打印模板（ADR-087）：`{object, mode?: record|list, paper?: {size: A4|A5|A3|Letter|<宽>x<高>mm, orientation: portrait|landscape, margin}, expand?: [ref], lines?: [组成关系], css?, body, watermark?, roles?}`。body 为 Go html/template：`.record.<字段>`、`range .lines.<关系>`（list 模式 `range .records`）、`.now` `.user` `.company`；函数 `date` `money` `rmb`（大写）`label` `seq` `sum` `link` `barcode` `qrcode` `pagebreak` 等。

### 常见错误
以下前六条是真实模型评测中最常见的错误（括号中为校验错误码，平台把错误交回时附修正指引）：
- **新建应用不完整**：每个对象的 Form 与 table 视图都必须有，并有覆盖全部对象的 Navigation 与至少一个非 admin 角色；分批提交时最后一批设 `final: true`（应用不完整时 final 不能结束本轮）。Navigation 只有一个，每个对象至少一个入口（`{view: <该对象的 table 视图>}` 或 `{object: <对象名>}`）：先提交了 Navigation、后续批次又新增对象时，要重新提交包含已有菜单项的完整 Navigation，不要另建第二个（错误码 `duplicate`）。
- **Workflow 运行时表达式**（错误码 `embedded_schema`）：`if`、`switch` 的 `when`、`for.in`、`catch.when`、`input.from`、`output.as`、`export.as` 必须整体写成 `'${ … }'`。`export.as` 是写入 context 的对象而不是变量名：写 `export: {as: '${ {"found": output} }'}`（之后用 `context.found`），不要写 `export: {as: found}`；`if: '${ input.amount > 100.0 }'`，不要写 `if: input.amount > 100`。
- **表达式引用不存在的字段**（错误码 `expr`，"未定义的字段"）：Role 的 `rows.filter`、校验、公式、`when` 只能引用该对象已声明的字段与系统列。一个权限项的 `objects` 列出多个对象时，filter 对每个对象都要成立——各对象字段不同时拆成每个对象一项；需要的字段（如 `assignee_dept`）先加到 Object 中。
- **Form 的 scope**（错误码 `reference`）：`scope: '#/properties/<字段名>'`，字段必须在该对象 `spec.schema.properties` 中声明；系统列（`owner_id`、`created_at` 等）不能作为表单控件。
- **引用尚未提交的资源**（错误码 `reference`，"… 不存在"）：分批提交时被引用的对象、角色、视图、审批等在后续批次提交即可（中间批次视为待定）；全部提交后仍不存在就是错误——例如审批人 `role: sales_director` 必须有同名 Role。
- **CEL 不支持字段访问**（错误码 `expr`，"类型 X 不支持字段访问"）：字段级 `x-zeokeel-validations` 中 `self` 是该字段的值，引用其他字段的规则（如 `self.end_date >= self.start_date`）写到对象级 `spec.schema.x-zeokeel-validations`；date / datetime 是 timestamp，取年月写 `self.d.getFullYear('Asia/Shanghai')`、`self.d.getMonth('Asia/Shanghai') + 1`（时区用应用的 timezone），不要写 `.year` / `.month`；enum 直接比较 `self.stage == 'won'`，没有 `.value` / `.label`；ref 的值是目标记录 id，不能 `self.customer.name`；校验、约束、守卫中写 `ref.customer.name`，公式中不能跨对象（用 `x-zeokeel-lookup` 带值）。
- 用 `self.x == null` 判空（应 `has(self.x)` / `!has(self.x)`）；money 字段与 int 常量比较（写 `1000.0`）。
- enum 用于 kanban / 状态机但没有 `x-zeokeel-type: enum` 或选项；状态字段出现在表单可编辑项中但不允许写入。
- ref 缺 `x-zeokeel-ref.object`；rollup 引用的 relation 未在 `spec.relations` 中声明；formula / rollup / autonumber 字段缺 `readOnly: true`。
- 流转、对象级 Action 名用了生成动词；Role 中引用不存在的流转 / 动作 / 对象；定义了名为 admin 的角色。
- 视图同时写多个类型配置；Navigation 引用不存在的视图；dashboard 的 aggregate 引用非分组类字段（groupBy 只能是 enum、user、department、ref、boolean 或日期截断）。
- Workflow 缺 `evaluate.language: cel`，document.name 与 metadata.name 不一致（`_` 换成 `-`）；system 流程调用其他应用能力；调用非幂等的 mutation。
