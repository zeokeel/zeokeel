// 明细子表的纯逻辑（组成关系，ADR-060，规格第 12.3.3 节）：列、行错误、合计与行操作。
import { isRecord } from '@zeokeel/api-client'
import type { ErrorObject } from 'ajv'
import { addDecimals } from './decimal.ts'
import { type FieldSchema, inferLogicalType, type Widget, widgetOf } from './widgets.ts'

export const COMPOSITION_KEY = 'x-zeokeel-composition'

/** 明细数组属性上的组成关系信息（由 @zeokeel/renderer 的 withCompositions 写入）。 */
export interface SubtableMeta {
  name: string
  minItems?: number
  maxItems?: number
  /** 底部合计的列。 */
  totals?: string[]
  titleField?: string
}

type Rec = Record<string, unknown>

/** isComposition：明细数组属性（带 x-zeokeel-composition）。 */
export function isComposition(s: FieldSchema | undefined): boolean {
  return !!s && s.type === 'array' && isRecord(s[COMPOSITION_KEY])
}

export function subtableMeta(s: FieldSchema): SubtableMeta {
  return (isRecord(s[COMPOSITION_KEY]) ? s[COMPOSITION_KEY] : { name: '' }) as unknown as SubtableMeta
}

export interface SubtableColumn {
  name: string
  title: string
  schema: FieldSchema
  widget: Widget
  required: boolean
  /** 可在行内编辑（非只读、非计算字段）。 */
  editable: boolean
  /** 数值列右对齐、可合计。 */
  numeric: boolean
}

/** 不放进子表的控件：附件、富文本、JSON（行内编辑不适合，后续可在行详情中编辑）。 */
const SKIP = new Set<Widget>(['upload', 'multiupload', 'richtext', 'json'])
const NUMERIC = new Set(['integer', 'decimal', 'money', 'percent'])

/** subtableColumns：明细子表的列（按字段顺序）。 */
export function subtableColumns(s: FieldSchema): SubtableColumn[] {
  const items = isRecord(s.items) ? (s.items as FieldSchema) : undefined
  const props = (items?.properties ?? {}) as Record<string, FieldSchema>
  const required = new Set(Array.isArray(items?.required) ? (items.required as string[]) : [])
  const out: SubtableColumn[] = []
  for (const [name, f] of Object.entries(props)) {
    const widget = widgetOf(f) ?? 'input'
    if (SKIP.has(widget)) continue
    const computed =
      f['x-zeokeel-formula'] !== undefined || f['x-zeokeel-rollup'] !== undefined || widget === 'readonly'
    out.push({
      name,
      title: f.title ?? name,
      schema: f,
      widget,
      required: required.has(name),
      editable: f.readOnly !== true && !computed,
      numeric: NUMERIC.has(inferLogicalType(f) ?? ''),
    })
  }
  return out
}

export interface SubtableErrors {
  /** 明细整体的错误（行数限制等）。 */
  table: string[]
  /** 行号 → 字段 → 错误文案。 */
  rows: Map<number, Record<string, string[]>>
}

/** rowErrors：属于明细 rel 的错误按行、字段分组（instancePath 为 /<rel>/<行号>/<字段>）。 */
export function rowErrors(rel: string, errors: readonly ErrorObject[]): SubtableErrors {
  const out: SubtableErrors = { table: [], rows: new Map() }
  const prefix = `/${rel}`
  for (const e of errors) {
    if (e.instancePath !== prefix && !e.instancePath.startsWith(`${prefix}/`)) continue
    const segs = e.instancePath.slice(prefix.length).split('/').filter(Boolean)
    const msg = e.message ?? ''
    if (segs.length === 0 || !/^\d+$/.test(segs[0] ?? '')) {
      out.table.push(msg)
      continue
    }
    const row = Number(segs[0])
    const missing = e.keyword === 'required' ? (e.params as { missingProperty?: unknown }).missingProperty : undefined
    const field = typeof missing === 'string' ? missing : (segs[1] ?? '')
    const r = out.rows.get(row) ?? {}
    r[field] = [...(r[field] ?? []), msg]
    out.rows.set(row, r)
  }
  return out
}

/** subtableTotals：合计列的和（十进制字符串精确相加，保留该列的小数位；数字直接相加）。 */
export function subtableTotals(
  columns: readonly SubtableColumn[],
  totals: readonly string[],
  rows: readonly Rec[],
): Record<string, string | number> {
  const out: Record<string, string | number> = {}
  for (const name of totals) {
    const col = columns.find((c) => c.name === name)
    if (!col) continue
    const vals = rows.map((r) => r[name]).filter((v) => v !== undefined && v !== null && v !== '')
    if (col.schema.type === 'string') {
      const t = inferLogicalType(col.schema)
      const scale =
        typeof col.schema['x-zeokeel-scale'] === 'number' ? col.schema['x-zeokeel-scale'] : t === 'money' ? 2 : 6
      out[name] = addDecimals(vals.map(String), scale)
    } else {
      out[name] = Number(
        vals.reduce<number>((a, v) => a + (typeof v === 'number' ? v : Number(v) || 0), 0).toPrecision(12),
      )
    }
  }
  return out
}

let seq = 0
const key = () => `n${Date.now().toString(36)}${(seq++).toString(36)}`

/** newRow：新增的空行（_key 为界面行键，提交时去掉）。 */
export function newRow(values: Rec = {}): Rec {
  return { ...values, _key: key() }
}

/** copyRow：复制一行为新行（不带 id、row_version）。 */
export function copyRow(r: Rec): Rec {
  const { id: _id, row_version: _rv, _key: _k, ...rest } = r
  return newRow(rest)
}

/** moveTarget：在第 row 行（共 count 行）按回车时要去的行；最后一行回车时新增一行（canAdd 为假时不动）。 */
export function moveTarget(
  row: number,
  count: number,
  up: boolean,
  canAdd: boolean,
): { row: number; add: boolean } | undefined {
  if (up) return row > 0 ? { row: row - 1, add: false } : undefined
  if (row < count - 1) return { row: row + 1, add: false }
  return canAdd ? { row: count, add: true } : undefined
}

/** 自动聚焦前的判断：焦点若已被用户 / 自动化移到别的可编辑控件（不是本次动作的目标或发起控件），不要再抢焦点。 */
export function allowAutoFocus(active: { editable: boolean; isTarget: boolean; isFrom: boolean } | null): boolean {
  if (!active?.editable) return true
  return active.isTarget || active.isFrom
}
