// 测试用的 <obj>.aggregate / query 过滤的最小实现（第 7.2.1 节、第 7.4 节的子集）：
// 过滤支持 and / eq / ne / in / is_null / lte / gte；分组支持字段名与 {field, trunc: month}；指标支持 count / sum。
import type { Args } from './backend.ts'

type Row = Record<string, unknown>

const idOf = (v: unknown): unknown => (v && typeof v === 'object' && 'id' in v ? (v as { id: unknown }).id : v)

export function matches(row: Row, f: unknown): boolean {
  if (!f || typeof f !== 'object') return true
  const n = f as { and?: unknown[]; or?: unknown[]; field?: string; op?: string; value?: unknown }
  if (n.and) return n.and.every((x) => matches(row, x))
  if (n.or) return n.or.some((x) => matches(row, x))
  const v = idOf(row[n.field ?? ''])
  switch (n.op) {
    case 'eq':
      return v === n.value
    case 'ne':
      return v !== n.value
    case 'in':
      return Array.isArray(n.value) && n.value.includes(v)
    case 'is_null':
      return v === null || v === undefined
    case 'lte':
      return v !== null && v !== undefined && String(v) <= String(n.value)
    case 'gte':
      return v !== null && v !== undefined && String(v) >= String(n.value)
    default:
      return true
  }
}

export function aggregate(rows: Iterable<Row>, a: Args): { items: Row[] } {
  const all = [...rows].filter((r) => matches(r, a.filter))
  const groups = ((a.groupBy as unknown[] | undefined) ?? []).map((g) =>
    typeof g === 'string' ? { field: g } : (g as { field: string; trunc?: string }),
  )
  const metrics = a.metrics as { fn: string; field?: string; as: string }[]
  const by = new Map<string, { key: Row; rows: Row[] }>()
  for (const r of all) {
    const key: Row = {}
    for (const g of groups) {
      const v = idOf(r[g.field])
      key[g.field] = g.trunc === 'month' && typeof v === 'string' ? `${v.slice(0, 7)}-01` : (v ?? null)
    }
    const k = JSON.stringify(key)
    const e = by.get(k) ?? { key, rows: [] }
    e.rows.push(r)
    by.set(k, e)
  }
  if (groups.length === 0 && by.size === 0) by.set('{}', { key: {}, rows: [] })
  const items = [...by.values()].map(({ key, rows }) => {
    const out: Row = { ...key }
    for (const m of metrics) {
      out[m.as] =
        m.fn === 'count' ? rows.length : rows.reduce((s, r) => s + Number(r[m.field ?? ''] ?? 0), 0).toFixed(2)
    }
    return out
  })
  return { items }
}
