/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export interface ObjectResource {
/**
 * <api-group>/v1alpha1 或 <api-group>/v1
 */
apiVersion: ("paas.example.com/v1alpha1" | "paas.example.com/v1")
kind: "Object"
metadata: Metadata
spec: ObjectSpec
}
export interface Metadata {
/**
 * api_name；同一应用、同一 kind 内唯一
 */
name: string
/**
 * 稳定 ID；新建时可省略，保存草稿时由平台生成，此后不可修改
 */
id?: string
/**
 * 默认语言的显示名
 */
title: string
titles?: Titles
/**
 * 说明；用于 MCP 工具描述
 */
description?: string
labels?: {
[k: string]: string | undefined
}
/**
 * <api-group>/ 前缀保留给平台
 */
annotations?: {
[k: string]: string | undefined
}
}
/**
 * 其他语言的显示名
 */
export interface Titles {
[k: string]: string | undefined
}
export interface ObjectSpec {
/**
 * 记录显示名取自哪个字段
 */
titleField: string
schema: Schema
/**
 * 反向关系（has_many），不产生列
 */
relations?: {
[k: string]: Relation | undefined
}
stateMachine?: StateMachine
indexes?: Index[]
search?: ObjectSearch
capabilities?: ObjectCapabilities
mcp?: ObjectMCP
/**
 * 默认继承 Application.spec.recordHistory.enabled
 */
history?: boolean
bi?: ObjectBI
/**
 * 对象级约束：汇总、过账、转换回写后也会重新检查
 */
constraints?: Constraint[]
/**
 * 服务时限：按工作日历计时，可暂停、预警、写回截止时间
 */
sla?: SLASpec[]
company?: CompanySpec
}
/**
 * JSON Schema 2020-12：字段、约束与对象级 CEL 规则
 */
export interface Schema {
$schema?: string
type?: ("string" | "number" | "integer" | "boolean" | "array" | "object")
title?: string
description?: string
format?: ("date" | "date-time" | "time" | "uuid" | "email" | "uri")
enum?: unknown[]
oneOf?: EnumOption[]
minLength?: number
maxLength?: number
pattern?: string
minimum?: number
maximum?: number
exclusiveMinimum?: number
exclusiveMaximum?: number
multipleOf?: number
minItems?: number
maxItems?: number
uniqueItems?: boolean
items?: Schema1
default?: unknown
readOnly?: boolean
examples?: unknown[]
required?: string[]
properties?: Properties
/**
 * 字段的稳定 ID（fld_ 前缀）
 */
"x-zeokeel-id"?: string
/**
 * 逻辑类型，见第 5.5.4 节
 */
"x-zeokeel-type"?: string
"x-zeokeel-precision"?: number
"x-zeokeel-scale"?: number
"x-zeokeel-ref"?: RefSpec
"x-zeokeel-file"?: FileSpec
"x-zeokeel-lookup"?: Lookup
/**
 * 同行计算公式（CEL）
 */
"x-zeokeel-formula"?: string
"x-zeokeel-rollup"?: Rollup
"x-zeokeel-autonumber"?: Autonumber
"x-zeokeel-sensitive"?: boolean
/**
 * P2：字段值加密存储，等值过滤经盲索引（第 5.5.10 节）
 */
"x-zeokeel-encrypted"?: boolean
"x-zeokeel-db"?: DBSpec
"x-zeokeel-validations"?: ValidationRule[]
"x-zeokeel-ui"?: UIHint
"x-zeokeel-titles"?: Titles1
}
export interface EnumOption {
const: unknown
title?: string
description?: string
}
export interface Schema1 {
$schema?: string
type?: ("string" | "number" | "integer" | "boolean" | "array" | "object")
title?: string
description?: string
format?: ("date" | "date-time" | "time" | "uuid" | "email" | "uri")
enum?: unknown[]
oneOf?: EnumOption[]
minLength?: number
maxLength?: number
pattern?: string
minimum?: number
maximum?: number
exclusiveMinimum?: number
exclusiveMaximum?: number
multipleOf?: number
minItems?: number
maxItems?: number
uniqueItems?: boolean
items?: Schema1
default?: unknown
readOnly?: boolean
examples?: unknown[]
required?: string[]
properties?: Properties
/**
 * 字段的稳定 ID（fld_ 前缀）
 */
"x-zeokeel-id"?: string
/**
 * 逻辑类型，见第 5.5.4 节
 */
"x-zeokeel-type"?: string
"x-zeokeel-precision"?: number
"x-zeokeel-scale"?: number
"x-zeokeel-ref"?: RefSpec
"x-zeokeel-file"?: FileSpec
"x-zeokeel-lookup"?: Lookup
/**
 * 同行计算公式（CEL）
 */
"x-zeokeel-formula"?: string
"x-zeokeel-rollup"?: Rollup
"x-zeokeel-autonumber"?: Autonumber
"x-zeokeel-sensitive"?: boolean
/**
 * P2：字段值加密存储，等值过滤经盲索引（第 5.5.10 节）
 */
"x-zeokeel-encrypted"?: boolean
"x-zeokeel-db"?: DBSpec
"x-zeokeel-validations"?: ValidationRule[]
"x-zeokeel-ui"?: UIHint
"x-zeokeel-titles"?: Titles1
}
export interface Properties {
[k: string]: Schema1 | undefined
}
export interface RefSpec {
object: string
/**
 * 跨应用时的目标应用 key（P1）
 */
app?: string
/**
 * 默认 restrict
 */
onDelete?: ("restrict" | "setNull" | "cascade")
/**
 * 级联选择：<目标对象字段>: <本对象字段>
 */
match?: {
[k: string]: string | undefined
}
}
export interface FileSpec {
/**
 * MIME 列表
 */
accept?: string[]
/**
 * 如 20MiB
 */
maxSize?: string
/**
 * multifile 的最大数量，默认 20
 */
maxCount?: number
}
/**
 * 带值：从关联记录拷贝字段值（ADR-064）
 */
export interface Lookup {
/**
 * 本对象的 ref 字段名，或 parent
 */
ref: string
/**
 * 目标记录的字段名
 */
field: string
/**
 * 默认 true；false 时为只读快照
 */
editable?: boolean
}
export interface Rollup {
relation: string
aggregate: ("count" | "sum" | "min" | "max" | "avg")
field?: string
/**
 * CEL 可翻译子集，变量 child
 */
filter?: string
mode?: ("sync" | "async")
}
export interface Autonumber {
/**
 * 如 OPP-{yyyy}-{seq:6}
 */
format: string
reset?: ("never" | "yearly" | "monthly")
}
export interface DBSpec {
notNull?: boolean
/**
 * 禁止使用：物理列名一律等于字段名
 */
column?: string
}
export interface ValidationRule {
rule: string
message: string
messageExpression?: string
reason?: ("FieldValueInvalid" | "FieldValueRequired" | "FieldValueForbidden" | "FieldValueDuplicate")
fieldPath?: string
optionalOldSelf?: boolean
when?: ("create" | "update" | "always")
}
export interface UIHint {
widget?: string
placeholder?: string
help?: string
location?: UILocation
/**
 * widget: camera 的照片水印：time、user、location
 */
watermark?: string[]
/**
 * money 字段的币种：ISO 4217 三位大写代码，缺省 CNY
 */
currency?: string
}
/**
 * widget: location 的参数
 */
export interface UILocation {
/**
 * 可接受的最大定位误差（米），超出时提示重新定位
 */
maxAccuracy?: number
}
/**
 * 多语言显示名：BCP 47 语言标记 → 显示名，缺省回落 title
 */
export interface Titles1 {
[k: string]: string | undefined
}
export interface Relation {
object: string
field: string
title?: string
/**
 * 组成关系：明细随单据一起保存
 */
composition?: boolean
/**
 * 明细最少行数，默认 0
 */
minItems?: number
/**
 * 明细最多行数，默认 200，上限 1000
 */
maxItems?: number
/**
 * CEL：明细可编辑的条件，self 为单据
 */
editableWhen?: string
/**
 * 明细排序字段，缺省 created_at,id
 */
orderBy?: string[]
}
export interface StateMachine {
/**
 * 状态字段名，必须是 enum 类型
 */
field: string
initial: string
transitions?: Transition[]
}
export interface Transition {
name: string
/**
 * 稳定 ID（trn_ 前缀）
 */
id?: string
title: string
/**
 * 起始状态列表；"*" 表示除 to 以外的所有状态
 * 
 * @minItems 1
 */
from: [string, ...(string)[]]
to: string
/**
 * CEL 守卫条件
 */
guard?: string
guardMessage?: string
requiredFields?: string[]
input?: Schema2
approval?: TransitionApproval
roles?: string[]
}
/**
 * 流转参数的 JSON Schema
 */
export interface Schema2 {
$schema?: string
type?: ("string" | "number" | "integer" | "boolean" | "array" | "object")
title?: string
description?: string
format?: ("date" | "date-time" | "time" | "uuid" | "email" | "uri")
enum?: unknown[]
oneOf?: EnumOption[]
minLength?: number
maxLength?: number
pattern?: string
minimum?: number
maximum?: number
exclusiveMinimum?: number
exclusiveMaximum?: number
multipleOf?: number
minItems?: number
maxItems?: number
uniqueItems?: boolean
items?: Schema1
default?: unknown
readOnly?: boolean
examples?: unknown[]
required?: string[]
properties?: Properties
/**
 * 字段的稳定 ID（fld_ 前缀）
 */
"x-zeokeel-id"?: string
/**
 * 逻辑类型，见第 5.5.4 节
 */
"x-zeokeel-type"?: string
"x-zeokeel-precision"?: number
"x-zeokeel-scale"?: number
"x-zeokeel-ref"?: RefSpec
"x-zeokeel-file"?: FileSpec
"x-zeokeel-lookup"?: Lookup
/**
 * 同行计算公式（CEL）
 */
"x-zeokeel-formula"?: string
"x-zeokeel-rollup"?: Rollup
"x-zeokeel-autonumber"?: Autonumber
"x-zeokeel-sensitive"?: boolean
/**
 * P2：字段值加密存储，等值过滤经盲索引（第 5.5.10 节）
 */
"x-zeokeel-encrypted"?: boolean
"x-zeokeel-db"?: DBSpec
"x-zeokeel-validations"?: ValidationRule[]
"x-zeokeel-ui"?: UIHint
"x-zeokeel-titles"?: Titles1
}
export interface TransitionApproval {
/**
 * Approval 资源名
 */
name: string
/**
 * CEL；省略表示总是需要
 */
when?: string
}
export interface Index {
/**
 * 稳定 ID（idx_ 前缀）
 */
id?: string
/**
 * @minItems 1
 */
fields: [string, ...(string)[]]
unique?: boolean
/**
 * 仅 unique 索引：空值视为相同
 */
nullsNotDistinct?: boolean
}
export interface ObjectSearch {
fields?: string[]
}
export interface ObjectCapabilities {
/**
 * 不生成的能力（生成动词）
 */
disabled?: string[]
}
export interface ObjectMCP {
tier?: ("core" | "extended" | "hidden")
/**
 * 覆盖生成能力的描述，键为生成动词或流转名
 */
descriptions?: {
[k: string]: string | undefined
}
/**
 * 覆盖生成能力的 MCP 工具名
 */
names?: {
[k: string]: string | undefined
}
}
export interface ObjectBI {
includeSensitive?: string[]
}
export interface Constraint {
name: string
/**
 * CEL；变量 self、oldSelf（可选）、ref、children、parent、now
 */
rule: string
message?: string
messageExpression?: string
}
export interface SLASpec {
/**
 * SLA 名，对象内唯一（小写字母、数字、下划线）
 */
name: string
title?: string
/**
 * 平台工作日历名；省略时取 Application.spec.calendar，再省略为 default
 */
calendar?: string
/**
 * CEL bool：何时开始计时，默认 true（创建即开始）
 */
start?: string
/**
 * CEL bool：为真时暂停计时
 */
pause?: string
/**
 * CEL bool：为真时停止计时（达成或超时）
 */
stop: string
/**
 * CEL duration：目标工作时长，按 self 求值
 */
target: string
/**
 * 到期前多久预警，如 1h、30m
 */
warnBefore?: string
fields?: SLAFields
onWarn?: SLAAction
onBreach?: SLAAction
}
/**
 * 把截止时间与状态写回记录字段（字段须只读）
 */
export interface SLAFields {
/**
 * datetime 字段：写回截止时间
 */
due?: string
/**
 * enum 字段：写回状态，取值须含 running、paused、met、breached
 */
state?: string
}
export interface SLAAction {
notify?: SLANotify
}
export interface SLANotify {
/**
 * user 字段名：通知该字段中的用户
 */
toField?: string
/**
 * 角色名：通知该角色的成员
 */
toRole?: string
}
/**
 * 组织内多公司：记录所属公司字段
 */
export interface CompanySpec {
/**
 * department 字段名，取值须为公司部门
 */
field: string
/**
 * primary（默认）：新建时为空则取创建者的主公司；none：不填
 */
default?: ("primary" | "none")
}
