// 视图筛选：快捷筛选与高级筛选生成第 7.2.1 节的 filter。
import { isEmptyValue } from '@zeokeel/api-client'
import type { FieldMeta } from './schema.ts'

export type FilterOp =
  | 'eq'
  | 'ne'
  | 'gt'
  | 'gte'
  | 'lt'
  | 'lte'
  | 'between'
  | 'in'
  | 'nin'
  | 'contains'
  | 'starts_with'
  | 'is_null'
  | 'has_any'
  | 'has_all'

export type FilterNode =
  | { field: string; op: string; value?: unknown }
  | { and: FilterNode[] }
  | { or: FilterNode[] }
  | { not: FilterNode }

export interface FilterRow {
  field: string
  op: FilterOp
  value: unknown
}

/** opsFor：字段类型可用的操作符（第 7.2.1 节）。 */
export function opsFor(f: FieldMeta): FilterOp[] {
  switch (f.type) {
    case 'text':
    case 'longtext':
    case 'email':
    case 'phone':
    case 'url':
    case 'autonumber':
      return ['eq', 'ne', 'contains', 'starts_with', 'in', 'nin', 'is_null']
    case 'integer':
    case 'decimal':
    case 'money':
    case 'percent':
      return ['eq', 'ne', 'gt', 'gte', 'lt', 'lte', 'between', 'in', 'nin', 'is_null']
    case 'date':
    case 'datetime':
      return ['eq', 'ne', 'gt', 'gte', 'lt', 'lte', 'between', 'is_null']
    case 'time':
      return ['eq', 'ne', 'gt', 'gte', 'lt', 'lte', 'is_null']
    case 'multienum':
    case 'multiuser':
      return ['has_any', 'has_all', 'is_null']
    case 'boolean':
      return ['eq', 'is_null']
    case 'richtext':
    case 'json':
    case 'multiref':
    case 'multifile':
    case 'file':
      return ['is_null']
    default:
      return ['eq', 'ne', 'in', 'nin', 'is_null']
  }
}

const isDecimal = (f: FieldMeta) => f.type === 'decimal' || f.type === 'money'
const norm = (f: FieldMeta, v: unknown): unknown =>
  isDecimal(f) && typeof v === 'number' ? String(v) : Array.isArray(v) ? v.map((x) => norm(f, x)) : v

/** quickFilterNode：快捷筛选的值 → 条件；空值不产生条件。 */
export function quickFilterNode(f: FieldMeta, v: unknown): FilterNode | undefined {
  if (isEmptyValue(v)) return undefined
  if (f.type === 'multienum' || f.type === 'multiuser') {
    return { field: f.name, op: 'has_any', value: Array.isArray(v) ? v : [v] }
  }
  if (Array.isArray(v)) return { field: f.name, op: 'in', value: norm(f, v) }
  if (f.type === 'text' || f.type === 'longtext' || f.type === 'email' || f.type === 'phone') {
    return { field: f.name, op: 'contains', value: String(v) }
  }
  return { field: f.name, op: 'eq', value: norm(f, v) }
}

export interface BuildFilterInput {
  base?: unknown
  quick?: Record<string, unknown>
  advanced?: readonly FilterRow[]
  fields: readonly FieldMeta[]
}

/** buildFilter：视图默认过滤 AND 快捷筛选 AND 高级筛选；只有一个条件时不包 and。 */
export function buildFilter(i: BuildFilterInput): FilterNode | undefined {
  const byName = new Map(i.fields.map((f) => [f.name, f]))
  const nodes: FilterNode[] = []
  if (i.base && typeof i.base === 'object') nodes.push(i.base as FilterNode)
  for (const [name, v] of Object.entries(i.quick ?? {})) {
    const f = byName.get(name)
    const n = f ? quickFilterNode(f, v) : undefined
    if (n) nodes.push(n)
  }
  for (const r of i.advanced ?? []) {
    const f = byName.get(r.field)
    if (!f) continue
    if (r.op === 'is_null') {
      nodes.push({ field: r.field, op: 'is_null', value: r.value !== false })
      continue
    }
    if (isEmptyValue(r.value)) continue
    nodes.push({ field: r.field, op: r.op, value: norm(f, r.value) })
  }
  if (nodes.length === 0) return undefined
  if (nodes.length === 1) return nodes[0]
  return { and: nodes }
}
