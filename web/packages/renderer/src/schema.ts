// 由对象 JSON Schema 得到字段元数据（规格第 5.5 节、第 12.3 节）。
import type { LogicalType } from '@zeokeel/cel'
import { inferLogicalType as inferType, type FieldSchema as JsonFormsFieldSchema } from '@zeokeel/jsonforms-antd'

export type { LogicalType } from '@zeokeel/cel'

/** 字段的 JSON Schema（平台扩展关键字以 x-zeokeel- 开头）。 */
export interface FieldSchema {
  type?: string
  title?: string
  description?: string
  format?: string
  enum?: readonly unknown[]
  oneOf?: ReadonlyArray<{ const?: unknown; title?: string }>
  items?: FieldSchema
  readOnly?: boolean
  'x-zeokeel-id'?: string
  'x-zeokeel-type'?: LogicalType
  'x-zeokeel-ref'?: { object: string; app?: string; match?: Record<string, string> }
  'x-zeokeel-access'?: Access
  'x-zeokeel-scale'?: number
  [key: string]: unknown
}

/** 对象的 JSON Schema（<app>.ui.manifest 返回，已按当前用户的字段权限标注 x-zeokeel-access）。 */
export interface ObjectSchema {
  type: 'object'
  title?: string
  required?: readonly string[]
  properties?: Readonly<Record<string, FieldSchema>>
  [key: string]: unknown
}

export type Access = 'read' | 'write' | 'none'

export interface EnumOption {
  value: string
  title: string
}

export interface FieldMeta {
  name: string
  id?: string
  title: string
  type: LogicalType | undefined
  access: Access
  required: boolean
  readOnly: boolean
  options: EnumOption[]
  ref?: { object: string; app?: string }
  schema: FieldSchema
}

/** inferLogicalType 按第 5.5.4 节的推断规则得到逻辑类型；无法推断时返回 undefined。 */
export function inferLogicalType(s: FieldSchema): LogicalType | undefined {
  return inferType(s as JsonFormsFieldSchema)
}

function optionsOf(s: FieldSchema): EnumOption[] {
  const src = s.items ?? s
  if (src.oneOf) {
    return src.oneOf
      .filter((o) => o.const !== undefined)
      .map((o) => ({ value: String(o.const), title: o.title ?? String(o.const) }))
  }
  if (src.enum) return src.enum.map((v) => ({ value: String(v), title: String(v) }))
  return []
}

/**
 * 字段对当前用户的访问级别（ADR-238）：列表、详情、表单、提交共用。读取 x-zeokeel-access；
 * 缺省时为 read（后端总是标注，缺省说明数据不完整，保守处理）；设计器预览、公开表单等没有用户上下文的场景显式传入 write。
 */
export function fieldAccess(s: FieldSchema | undefined, fallback: Access = 'read'): Access {
  return s?.['x-zeokeel-access'] ?? fallback
}

/** fieldsOf 按声明顺序列出当前用户可读的字段（排除 x-zeokeel-access: none）。 */
export function fieldsOf(schema: ObjectSchema): FieldMeta[] {
  const required = new Set(schema.required ?? [])
  const out: FieldMeta[] = []
  for (const [name, s] of Object.entries(schema.properties ?? {})) {
    const access = fieldAccess(s)
    // 组成明细（ADR-060）不是字段：在表单中为明细子表，详情中为明细表格
    if (access === 'none' || s['x-zeokeel-composition'] !== undefined) continue
    const f: FieldMeta = {
      name,
      title: s.title ?? name,
      type: inferLogicalType(s),
      access,
      required: required.has(name),
      readOnly: s.readOnly === true,
      options: optionsOf(s),
      schema: s,
    }
    if (s['x-zeokeel-id']) f.id = s['x-zeokeel-id']
    if (s['x-zeokeel-ref']) f.ref = s['x-zeokeel-ref']
    out.push(f)
  }
  return out
}

/** listColumns：没有 View 时自动生成的 table 视图取前 8 个字段（第 5.11 节）。 */
export function listColumns(schema: ObjectSchema, max = 8): FieldMeta[] {
  return fieldsOf(schema).slice(0, max)
}

/** detailFields：自动生成的 detail 视图显示全部字段（第 5.11 节）。 */
export function detailFields(schema: ObjectSchema): FieldMeta[] {
  return fieldsOf(schema)
}
