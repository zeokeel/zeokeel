// 单据转换（Conversion，ADR-066，第 12.3.4 节）：转换按钮的可用性、对话框中的可转明细与提交参数。

import { isRecord } from '@zeokeel/api-client'
import { toCelRecord } from '@zeokeel/cel'
import type { NamedAction } from './actions.ts'
import type { LockEnv } from './composition.ts'
import { inferLogicalType, type ObjectSchema } from './schema.ts'

type Rec = Record<string, unknown>

/** 对话框中的一行源明细。没有数量字段（整行转换）时 total / done / left / qty 为 undefined。 */
export interface ConversionRow {
  id: string
  row: Rec
  total?: number
  done?: number
  left?: number
  /** 本次转换数量（默认为可转数量）。 */
  qty?: number
}

const num = (v: unknown): number => {
  const n = typeof v === 'number' ? v : typeof v === 'string' && v !== '' ? Number(v) : 0
  return Number.isFinite(n) ? n : 0
}
const clean = (n: number) => Number(n.toPrecision(12))

/** conversionRows：源单据中还有可转数量的明细（按数量字段与已转数量字段计算）。 */
export function conversionRows(a: NamedAction, record: Rec): ConversionRow[] {
  const l = a.lines
  if (!l) return []
  const rows = Array.isArray(record[l.from]) ? (record[l.from] as unknown[]).filter(isRecord) : []
  const out: ConversionRow[] = []
  for (const r of rows) {
    if (typeof r.id !== 'string') continue
    if (!l.quantity) {
      out.push({ id: r.id, row: r })
      continue
    }
    const total = num(r[l.quantity])
    const done = l.converted ? num(r[l.converted]) : 0
    const left = clean(total - done)
    if (left <= 0) continue
    out.push({ id: r.id, row: r, total, done, left, qty: left })
  }
  return out
}

/** conversionArgs：转换能力的入参 {id, lines?: [{source, qty?}]}；本次数量为 0 的行不转换。 */
export function conversionArgs(id: string, rows: readonly ConversionRow[] | undefined): Rec {
  if (!rows) return { id }
  const lines = rows
    .filter((r) => r.qty === undefined || r.qty > 0)
    .map((r) => (r.qty === undefined ? { source: r.id } : { source: r.id, qty: r.qty }))
  return { id, lines }
}

/**
 * conversionUnavailable：按已保存的源单据求值转换条件（when，self 为源单据）为假时不可用。
 * when 引用跨对象变量（whenServerOnly）或求值出错时视为可用，以服务端判定为准。
 */
export function conversionUnavailable(a: NamedAction, record: Rec, schema: ObjectSchema, env: LockEnv): boolean {
  if (a.kind !== 'conversion' || !a.when || a.whenServerOnly) return false
  try {
    const types: Record<string, NonNullable<ReturnType<typeof inferLogicalType>>> = {}
    for (const [k, s] of Object.entries(schema.properties ?? {})) {
      const t = inferLogicalType(s)
      if (t) types[k] = t
    }
    const self = Object.fromEntries(
      Object.entries(record).filter(
        ([, v]) => (v !== null && v !== undefined && !Array.isArray(v)) || (Array.isArray(v) && !v.some(isRecord)),
      ),
    )
    return !env.cel.evaluateBool(a.when, {
      self: toCelRecord(self, types, env.timeZone),
      user: env.user,
      now: new Date(),
    })
  } catch {
    return false
  }
}
