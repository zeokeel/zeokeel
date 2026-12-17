// 组成关系（主从单据，ADR-060，规格第 12.3.3 节）：明细作为单据 schema 中的数组属性参与表单、校验与提交。
// manifest 加载后由 withCompositions 注入（不改变后端下发的对象 schema 形状）；列表与详情字段（fieldsOf）跳过它。

import { isRecord } from '@zeokeel/api-client'
import { type Cel, type CelUser, toCelRecord } from '@zeokeel/cel'
import type { Option } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import type { CompositionInfo, UiManifest } from './manifest.ts'
import { type FieldSchema, fieldAccess, inferLogicalType, type ObjectSchema } from './schema.ts'

/** 明细数组属性上的标记（jsonforms-antd 的明细子表控件与移动端卡片列表据此渲染）。 */
export const COMPOSITION = 'x-zeokeel-composition'

/** 明细数组属性上的组成关系信息。 */
export interface CompositionMeta extends CompositionInfo {
  /** 明细对象的显示名字段（移动端卡片标题）。 */
  titleField?: string
  /** 底部合计的列：被单据汇总求和的字段，以及计算得到的金额字段。 */
  totals: string[]
}

/** x-zeokeel-lookup（ADR-064）。 */
export interface LookupSpec {
  ref: string
  field: string
  editable?: boolean
}

type Rec = Record<string, unknown>
type Props = Record<string, FieldSchema>

/** compositionOf：属性是明细数组时返回组成关系信息。 */
export function compositionOf(s: FieldSchema | undefined): CompositionMeta | undefined {
  const c = s?.[COMPOSITION]
  return isRecord(c) ? (c as unknown as CompositionMeta) : undefined
}

/** lookupOf：字段的带值设置。 */
export function lookupOf(s: FieldSchema | undefined): LookupSpec | undefined {
  const l = s?.['x-zeokeel-lookup']
  return isRecord(l) && typeof l.ref === 'string' && typeof l.field === 'string'
    ? (l as unknown as LookupSpec)
    : undefined
}

/** compositionFields：单据 schema 中的明细数组属性（按声明顺序）。 */
export function compositionFields(
  schema: ObjectSchema,
): Array<{ name: string; meta: CompositionMeta; items: ObjectSchema }> {
  const out: Array<{ name: string; meta: CompositionMeta; items: ObjectSchema }> = []
  for (const [name, s] of Object.entries(schema.properties ?? {})) {
    const meta = compositionOf(s)
    if (meta && isRecord(s.items)) out.push({ name, meta, items: s.items as unknown as ObjectSchema })
  }
  return out
}

export interface CompositionTexts {
  /** 带值来源不可读时的占位提示（"保存后带出"）。 */
  lookupLater: string
}

const INJECTED = Symbol('compositions')

/** 带值来源字段对当前用户是否可读（目标对象在 manifest 中且字段不是 none）。 */
function lookupReadable(m: UiManifest, props: Props, l: LookupSpec, parent?: ObjectSchema): boolean {
  if (l.ref === 'parent') {
    const s = parent?.properties?.[l.field]
    return !!s && fieldAccess(s) !== 'none'
  }
  const target = props[l.ref]?.['x-zeokeel-ref']?.object
  const s = target ? m.objects[target]?.schema.properties?.[l.field] : undefined
  return !!s && fieldAccess(s) !== 'none'
}

/** 字段的带值处理：不可改的带值字段只读；来源不可读时占位 "保存后带出"。 */
function lookupField(m: UiManifest, props: Props, s: FieldSchema, texts: CompositionTexts, parent?: ObjectSchema) {
  const l = lookupOf(s)
  if (!l) return s
  let out = s
  if (l.editable === false) out = { ...out, readOnly: true }
  if (!lookupReadable(m, props, l, parent)) {
    out = { ...out, 'x-zeokeel-ui': { ...(out['x-zeokeel-ui'] as Rec | undefined), placeholder: texts.lookupLater } }
  }
  return out
}

function itemsSchema(
  m: UiManifest,
  c: CompositionInfo,
  child: ObjectSchema,
  parent: ObjectSchema,
  texts: CompositionTexts,
) {
  const src = (child.properties ?? {}) as Props
  const props: Props = {}
  for (const [name, s] of Object.entries(src)) {
    if (name === c.fk) continue
    const access = fieldAccess(s)
    if (access === 'none') continue
    const f = lookupField(m, src, access === 'read' ? { ...s, readOnly: true } : s, texts, parent)
    props[name] = f
  }
  const out: ObjectSchema = { type: 'object', properties: props }
  if (child.required) out.required = child.required.filter((r) => r in props)
  if (child['x-zeokeel-validations']) out['x-zeokeel-validations'] = child['x-zeokeel-validations']
  return out
}

function totalsOf(parent: ObjectSchema, rel: string, items: ObjectSchema): string[] {
  const props = items.properties ?? {}
  const out = new Set<string>()
  for (const s of Object.values(parent.properties ?? {})) {
    const r = s['x-zeokeel-rollup']
    if (isRecord(r) && r.relation === rel && r.aggregate === 'sum' && !r.filter && typeof r.field === 'string') {
      if (r.field in props) out.add(r.field)
    }
  }
  for (const [name, s] of Object.entries(props)) {
    if (s['x-zeokeel-type'] === 'money' && typeof s['x-zeokeel-formula'] === 'string') out.add(name)
  }
  return Object.keys(props).filter((n) => out.has(n))
}

/**
 * withCompositions：给有组成关系的对象 schema 加入明细数组属性（键为关系名，items 为明细字段：去掉外键与不可读字段），
 * 并处理带值字段（不可改的只读、来源不可读时占位提示）。明细对象不在 manifest 中（不可读）时不加入。不修改输入；
 * 已处理过的 manifest 原样返回。
 */
export function withCompositions(m: UiManifest, texts: CompositionTexts): UiManifest {
  if ((m as unknown as Record<symbol, unknown>)[INJECTED]) return m
  const objects: UiManifest['objects'] = {}
  for (const [name, o] of Object.entries(m.objects)) {
    const src = (o.schema.properties ?? {}) as Props
    const props: Props = {}
    for (const [f, s] of Object.entries(src)) props[f] = lookupField(m, src, s, texts)
    for (const c of o.compositions ?? []) {
      const child = m.objects[c.object]
      if (!child || c.name in props) continue
      const items = itemsSchema(m, c, child.schema, o.schema, texts)
      const meta: CompositionMeta = { ...c, totals: totalsOf(o.schema, c.name, items) }
      if (child.titleField) meta.titleField = child.titleField
      props[c.name] = {
        type: 'array',
        title: c.title ?? child.title ?? c.name,
        items: items as unknown as FieldSchema,
        // 后端不为明细标注 x-zeokeel-access（字段缺省按 read，ADR-238）：明细的可编辑性由 editable / editableWhen 决定
        'x-zeokeel-access': 'write',
        [COMPOSITION]: meta,
      }
    }
    objects[name] = { ...o, schema: { ...o.schema, properties: props } }
  }
  const out = { ...m, objects }
  Object.defineProperty(out, INJECTED, { value: true })
  return out
}

const SYSTEM = new Set(['created_at', 'created_by', 'updated_at', 'updated_by', 'owner_id', 'deleted_at', 'deleted_by'])

/** linesFromRecord：get（expand 明细）返回的明细 → 表单行；关联的 {id, title} 转为 ID，显示名按 "<关系>.<字段>" 汇总。 */
export function linesFromRecord(
  rel: string,
  items: ObjectSchema,
  value: unknown,
): { rows: Rec[]; labels: Record<string, Option[]> } {
  const props = items.properties ?? {}
  const labels: Record<string, Option[]> = {}
  const rows: Rec[] = []
  for (const r of Array.isArray(value) ? value : []) {
    if (!isRecord(r)) continue
    const row: Rec = {}
    for (const [k, v] of Object.entries(r)) {
      if (k === 'id' || k === 'row_version') {
        row[k] = v
        continue
      }
      if (!(k in props) || SYSTEM.has(k)) continue
      if (isRecord(v) && typeof v.id === 'string') {
        row[k] = v.id
        const key = `${rel}.${k}`
        labels[key] ??= []
        if (!labels[key].some((o) => o.value === v.id)) {
          labels[key].push({ value: v.id, label: typeof v.title === 'string' ? v.title : v.id })
        }
      } else {
        row[k] = v
      }
    }
    rows.push(row)
  }
  return { rows, labels }
}

const empty = (v: unknown) => v === undefined || v === null || v === ''
const same = (a: unknown, b: unknown): boolean => JSON.stringify(a ?? null) === JSON.stringify(b ?? null)

function writableItems(items: ObjectSchema): string[] {
  return Object.entries(items.properties ?? {})
    .filter(
      ([, s]) =>
        s.readOnly !== true &&
        fieldAccess(s) === 'write' &&
        s['x-zeokeel-formula'] === undefined &&
        s['x-zeokeel-rollup'] === undefined &&
        s['x-zeokeel-type'] !== 'autonumber',
    )
    .map(([n]) => n)
}

/** createLines：新建单据时的明细数组：每行只含可写字段，省略空值。 */
export function createLines(items: ObjectSchema, rows: readonly Rec[]): Rec[] {
  const fields = writableItems(items)
  return rows.map((r) => {
    const out: Rec = {}
    for (const k of fields) if (!empty(r[k])) out[k] = r[k]
    return out
  })
}

/**
 * updateLines：编辑单据时的明细补丁（第 10.4.3 节）：新增行不带 id；修改行带 id、row_version 与变化的字段（清空为 null）；
 * 删除的行 {id, row_version, _delete: true}。rowOf[i] 为补丁第 i 项对应的表单行号（删除为 -1），用于把服务端的
 * "lines[i].字段" 错误定位回表单行。
 */
export function updateLines(
  items: ObjectSchema,
  original: readonly Rec[],
  rows: readonly Rec[],
): { items: Rec[]; rowOf: number[] } {
  const fields = writableItems(items)
  const byId = new Map(original.filter((r) => typeof r.id === 'string').map((r) => [r.id as string, r]))
  const kept = new Set<string>()
  const out: Rec[] = []
  const rowOf: number[] = []
  rows.forEach((r, i) => {
    const id = typeof r.id === 'string' ? r.id : undefined
    const old = id ? byId.get(id) : undefined
    if (!id || !old) {
      const n: Rec = {}
      for (const k of fields) if (!empty(r[k])) n[k] = r[k]
      out.push(n)
      rowOf.push(i)
      return
    }
    kept.add(id)
    const patch: Rec = { id, row_version: old.row_version }
    let changed = false
    for (const k of fields) {
      if (same(old[k], r[k])) continue
      patch[k] = empty(r[k]) ? null : r[k]
      changed = true
    }
    if (changed) {
      out.push(patch)
      rowOf.push(i)
    }
  })
  for (const r of original) {
    if (typeof r.id === 'string' && !kept.has(r.id)) {
      out.push({ id: r.id, row_version: r.row_version, _delete: true })
      rowOf.push(-1)
    }
  }
  return { items: out, rowOf }
}

/** 关系名 → 补丁项对应的表单行号。 */
export type LineMaps = Readonly<Record<string, readonly number[]>>

/**
 * serverPath：服务端 fieldErrors 的 field（"lines[3].qty"、"customer.name"）→ 表单的 instancePath（"/lines/3/qty"）。
 * 给出 maps 时按请求中的行号映射回表单行；对应已删除的行时定位到明细整体。
 */
export function serverPath(field: string, maps: LineMaps = {}): string {
  const segs: string[] = []
  for (const part of field.replace(/^\./, '').split('.')) {
    if (part === '') continue
    const m = /^([^[\]]+)((?:\[\d+\])*)$/.exec(part)
    if (!m) {
      segs.push(part)
      continue
    }
    segs.push(m[1] as string)
    for (const idx of (m[2] ?? '').matchAll(/\[(\d+)\]/g)) segs.push(idx[1] as string)
  }
  const rel = segs[0]
  const idx = segs[1]
  if (rel !== undefined && idx !== undefined && /^\d+$/.test(idx) && maps[rel]) {
    const row = maps[rel][Number(idx)]
    if (row === undefined || row < 0) return `/${rel}`
    segs[1] = String(row)
  }
  return `/${segs.join('/')}`
}

type T = (key: string, o?: Record<string, unknown>) => string

/** compositionErrors：明细行数限制（少于 minItems、多于 maxItems）的错误，在明细整体上报告。 */
export function compositionErrors(schema: ObjectSchema, data: Rec, t: T): ErrorObject[] {
  const out: ErrorObject[] = []
  for (const { name, meta } of compositionFields(schema)) {
    const rows = Array.isArray(data[name]) ? (data[name] as unknown[]) : []
    const err = (key: string, count: number) =>
      out.push({
        instancePath: `/${name}`,
        message: t(key, { count }),
        keyword: 'x-zeokeel-composition',
        schemaPath: '',
        params: {},
      })
    if (meta.minItems > 0 && rows.length < meta.minItems) err('lines.minItems', meta.minItems)
    else if (meta.maxItems > 0 && rows.length > meta.maxItems) err('lines.maxItems', meta.maxItems)
  }
  return out
}

export interface LockEnv {
  cel: Cel
  user: CelUser
  timeZone: string
}

/**
 * lockLines：按已保存的单据求值明细可编辑条件（editableWhen，self 为单据），为假时把明细标为只读。
 * 条件求值出错（例如引用了界面拿不到的变量）时不锁定，以保存时服务端的判定为准。不修改输入。
 */
export function lockLines(schema: ObjectSchema, record: Rec, env: LockEnv, now: Date = new Date()): ObjectSchema {
  const locked = compositionFields(schema).filter(({ meta }) => {
    if (!meta.editableWhen) return false
    try {
      const types: Record<string, NonNullable<ReturnType<typeof inferLogicalType>>> = {}
      for (const [k, s] of Object.entries(schema.properties ?? {})) {
        const t = inferLogicalType(s)
        if (t) types[k] = t
      }
      const self = Object.fromEntries(Object.entries(record).filter(([, v]) => v !== null && v !== undefined))
      return !env.cel.evaluateBool(meta.editableWhen, {
        self: toCelRecord(self, types, env.timeZone),
        user: env.user,
        now,
      })
    } catch {
      return false
    }
  })
  if (locked.length === 0) return schema
  const props = { ...(schema.properties ?? {}) }
  for (const l of locked) props[l.name] = { ...props[l.name], readOnly: true }
  return { ...schema, properties: props }
}
