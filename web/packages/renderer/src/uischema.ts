// UI Schema 的加载预处理（规格第 12.3.3 节、第 5.10 节）。

import { isRecord } from '@zeokeel/api-client'
import { type Cel, type CelUser, type FieldTypes, toCelRecord } from '@zeokeel/cel'
import { COMPOSITION, compositionFields, compositionOf } from './composition.ts'
import { type Access, fieldAccess, fieldsOf, type ObjectSchema } from './schema.ts'

export interface FormShapeOptions {
  /** 不出现在表单中的字段（状态机字段，第 5.5.7 节）。 */
  exclude?: readonly string[]
  /** 表单模式：create 时有 default 的字段不必填（与 create 的 inputSchema 一致，第 12.3.4 节、第 10.4.3 节）。 */
  mode?: 'create' | 'edit'
  /** 字段缺少 x-zeokeel-access 时的访问级别（缺省 read，ADR-238）；设计器预览、公开表单显式传 write。 */
  defaultAccess?: Access
}

/** formSchema：按字段权限得到表单用的 JSON Schema：去掉不可读字段，只读访问的字段标 readOnly。不修改输入。 */
export function formSchema(schema: ObjectSchema, o: FormShapeOptions = {}): ObjectSchema {
  const exclude = new Set(o.exclude ?? [])
  const props: Record<string, NonNullable<ObjectSchema['properties']>[string]> = {}
  for (const [name, s] of Object.entries(schema.properties ?? {})) {
    if (exclude.has(name)) continue
    const access = fieldAccess(s, o.defaultAccess)
    if (access === 'none') continue
    // 组成明细：编辑已有单据时按单据的 update 授权（新建单据总是可录入明细，ADR-060）
    const lines = compositionOf(s)
    const locked = access === 'read' || (lines !== undefined && o.mode === 'edit' && !lines.editable)
    props[name] = locked ? { ...s, readOnly: true } : s
  }
  const out: ObjectSchema = { ...schema, properties: props }
  if (schema.required) {
    out.required = schema.required.filter(
      (r) => r in props && !(o.mode === 'create' && props[r]?.default !== undefined),
    )
  }
  return out
}

/** 运行时默认值（$me、$today、$now±N 等）由服务端写入管道填充，表单中不按字面量预填。 */
const isRuntimeDefault = (v: unknown) => typeof v === 'string' && v.startsWith('$')

/** createDefaults：新建表单的初始数据，只含可写字段的常量默认值（第 12.3.4 节）。 */
export function createDefaults(schema: ObjectSchema, o: FormShapeOptions = {}): Record<string, unknown> {
  const exclude = new Set(o.exclude ?? [])
  const out: Record<string, unknown> = {}
  for (const [name, s] of Object.entries(schema.properties ?? {})) {
    if (s[COMPOSITION] !== undefined && !exclude.has(name)) {
      out[name] = []
      continue
    }
    if (exclude.has(name) || s.default === undefined || isRuntimeDefault(s.default)) continue
    if (fieldAccess(s, o.defaultAccess) !== 'write' || s.readOnly) continue
    out[name] = structuredClone(s.default)
  }
  return out
}

/** defaultUiSchema：没有 Form 时按字段顺序为每个非只读字段生成一个 Control（第 5.10 节）。 */
export function defaultUiSchema(schema: ObjectSchema, o: FormShapeOptions = {}): Record<string, unknown> {
  const exclude = new Set(o.exclude ?? [])
  return {
    type: 'VerticalLayout',
    elements: [
      ...fieldsOf(schema)
        .filter((f) => !f.readOnly && !exclude.has(f.name))
        .map((f) => f.name),
      // 组成明细（明细子表）放在最后（第 12.3.3 节）
      ...compositionFields(schema)
        .map((c) => c.name)
        .filter((n) => !exclude.has(n)),
    ].map((name) => ({ type: 'Control', scope: `#/properties/${name}` })),
  }
}

/** 预处理后仍存在未知条件类型：渲染器报错而不是渲染（第 12.3.3 节）。 */
export class UnknownConditionError extends Error {
  readonly conditionType: string
  constructor(type: string) {
    super(`不支持的规则条件：${type}`)
    this.name = 'UnknownConditionError'
    this.conditionType = type
  }
}

export interface CelContext {
  cel: Cel
  user: CelUser
  /** 字段逻辑类型，用于把表单数据转换为 CEL 值。 */
  types: FieldTypes
  now: () => Date
  /** 应用时区；省略时为 UTC。 */
  timeZone?: string
}

type Json = Record<string, unknown>

function celCondition(expression: string, ctx: CelContext) {
  return {
    scope: '#',
    validate: (c: { fullData?: unknown }): boolean => {
      // self = fullData 去掉值为 null / undefined 的键（第 5.15.1 节），并按字段类型转换
      const data = isRecord(c.fullData) ? c.fullData : {}
      try {
        return ctx.cel.evaluateBool(expression, {
          self: toCelRecord(data, ctx.types, ctx.timeZone ?? 'UTC'),
          user: ctx.user,
          now: ctx.now(),
        })
      } catch (e) {
        console.warn('表单条件求值出错，按 false 处理', expression, e)
        return false
      }
    },
  }
}

function condition(c: unknown, ctx: CelContext): Json {
  if (!isRecord(c)) throw new UnknownConditionError(String(c))
  const type = typeof c.type === 'string' ? c.type : undefined
  if (type === 'x-zeokeel-cel') {
    if (typeof c.expression !== 'string') throw new UnknownConditionError('x-zeokeel-cel（缺少 expression）')
    return celCondition(c.expression, ctx)
  }
  if (type === 'AND' || type === 'OR') {
    const list = Array.isArray(c.conditions) ? c.conditions : []
    return { ...c, conditions: list.map((x) => condition(x, ctx)) }
  }
  if (type === 'LEAF') return c
  if (type === undefined && 'schema' in c) return c
  throw new UnknownConditionError(type ?? JSON.stringify(c))
}

function fieldOfScope(scope: unknown): string | undefined {
  if (typeof scope !== 'string') return undefined
  const m = /^#\/properties\/([^/]+)/.exec(scope)
  return m?.[1]
}

function element(el: unknown, schema: ObjectSchema, ctx: CelContext): Json | undefined {
  if (!isRecord(el)) return undefined
  const out: Json = { ...el }
  if (el.type === 'Control') {
    const f = fieldOfScope(el.scope)
    const fs = f ? schema.properties?.[f] : undefined
    // 不可读（或不存在）的字段不渲染（第 5.10 节）
    if (!fs || fieldAccess(fs) === 'none') return undefined
  }
  if (isRecord(el.rule)) out.rule = { ...el.rule, condition: condition(el.rule.condition, ctx) }
  if (Array.isArray(el.elements)) {
    out.elements = el.elements.map((x) => element(x, schema, ctx)).filter((x): x is Json => x !== undefined)
  }
  return out
}

/**
 * prepareUiSchema：把每个 x-zeokeel-cel 条件转换为 ValidateFunctionCondition，移除不可读字段的 Control；
 * 遇到未知条件类型抛出 UnknownConditionError。不修改输入。
 */
export function prepareUiSchema(uischema: unknown, schema: ObjectSchema, ctx: CelContext): Json {
  const out = element(uischema, schema, ctx) ?? { type: 'VerticalLayout', elements: [] }
  // Form 中没有放明细子表时追加在最后：否则有组成关系的单据无法录入明细（第 12.3.3 节）
  const used = new Set<string>()
  const walk = (el: unknown) => {
    if (!isRecord(el)) return
    const f = fieldOfScope(el.scope)
    if (el.type === 'Control' && f) used.add(f)
    if (Array.isArray(el.elements)) el.elements.forEach(walk)
  }
  walk(out)
  const missing = compositionFields(schema).filter((c) => !used.has(c.name))
  if (missing.length === 0) return out
  const extra = missing.map((c) => ({ type: 'Control', scope: `#/properties/${c.name}` }))
  if (out.type === 'Categorization') {
    return { type: 'VerticalLayout', elements: [out, ...extra] }
  }
  return { ...out, elements: [...(Array.isArray(out.elements) ? out.elements : []), ...extra] }
}
