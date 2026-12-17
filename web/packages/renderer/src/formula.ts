// 计算字段（x-zeokeel-formula）的表单内实时预览（第 12.3.3 节）。

import { isRecord } from '@zeokeel/api-client'
import { type Cel, type CelUser, roundHalfEven, toCelRecord } from '@zeokeel/cel'
import { addDecimals } from '@zeokeel/jsonforms-antd'
import { compositionFields } from './composition.ts'
import { inferLogicalType, type ObjectSchema } from './schema.ts'
import { fieldTypes } from './validation.ts'

export interface FormulaContext {
  cel: Cel
  user: CelUser
  now: Date
  timeZone: string
}

function toFieldValue(s: NonNullable<ObjectSchema['properties']>[string], v: unknown): unknown {
  const t = inferLogicalType(s)
  if (typeof v === 'bigint') return Number(v)
  if (v instanceof Date) return t === 'date' ? v.toISOString().slice(0, 10) : v.toISOString()
  if ((t === 'money' || t === 'decimal') && typeof v === 'number' && s.type === 'string') {
    const scale = typeof s['x-zeokeel-scale'] === 'number' ? s['x-zeokeel-scale'] : t === 'money' ? 2 : 6
    return roundHalfEven(v, scale).toFixed(scale)
  }
  return v
}

type Rec = Record<string, unknown>

const scaleOf = (s: NonNullable<ObjectSchema['properties']>[string]) => {
  const t = inferLogicalType(s)
  return typeof s['x-zeokeel-scale'] === 'number' ? s['x-zeokeel-scale'] : t === 'money' ? 2 : 6
}

/** rollup 的界面预览：只预览组成明细上不带筛选条件的 sum / count / avg / min / max（权威值以保存后为准）。 */
function previewRollup(
  s: NonNullable<ObjectSchema['properties']>[string],
  rows: readonly Rec[],
  items: ObjectSchema,
): unknown {
  const r = s['x-zeokeel-rollup'] as { aggregate?: string; field?: string }
  if (r.aggregate === 'count') return rows.length
  const f = r.field ? items.properties?.[r.field] : undefined
  if (!f || !r.field) return undefined
  const field = r.field
  const vals = rows.map((x) => x[field]).filter((v) => v !== undefined && v !== null && v !== '')
  const decimalString = s.type === 'string'
  const nums = vals.map(Number).filter(Number.isFinite)
  switch (r.aggregate) {
    case 'sum':
      if (decimalString) return addDecimals(vals.map(String), scaleOf(s))
      return nums.reduce((a, b) => a + b, 0)
    case 'avg': {
      if (nums.length === 0) return undefined
      const avg = nums.reduce((a, b) => a + b, 0) / nums.length
      return toFieldValue(s, avg)
    }
    case 'min':
    case 'max': {
      if (nums.length === 0) return undefined
      const v = r.aggregate === 'min' ? Math.min(...nums) : Math.max(...nums)
      return toFieldValue(s, v)
    }
    default:
      return undefined
  }
}

/**
 * applyFormulas 返回填入公式结果的新数据；求值出错时该字段为空。组成明细逐行计算行内公式，单据上对明细的汇总
 * （不带筛选条件时）按当前明细实时预览，再计算单据公式。没有公式、汇总预览时返回原对象。
 */
export function applyFormulas(
  schema: ObjectSchema,
  data: Record<string, unknown>,
  c: FormulaContext,
): Record<string, unknown> {
  const lines = compositionFields(schema)
  const formulas = Object.entries(schema.properties ?? {}).filter(([, s]) => typeof s['x-zeokeel-formula'] === 'string')
  const rollups = Object.entries(schema.properties ?? {}).filter(([, s]) => {
    const r = s['x-zeokeel-rollup']
    return isRecord(r) && !r.filter && lines.some((l) => l.name === r.relation)
  })
  if (formulas.length === 0 && lines.length === 0) return data
  const out: Rec = { ...data }
  for (const l of lines) {
    if (!Array.isArray(data[l.name])) continue
    out[l.name] = (data[l.name] as unknown[]).map((row) => (isRecord(row) ? applyFormulas(l.items, row, c) : row))
  }
  for (const [name, s] of rollups) {
    const rel = (s['x-zeokeel-rollup'] as { relation: string }).relation
    const l = lines.find((x) => x.name === rel)
    if (!l) continue
    const rows = Array.isArray(out[rel]) ? (out[rel] as unknown[]).filter(isRecord) : []
    out[name] = previewRollup(s, rows, l.items)
  }
  if (formulas.length === 0) return out
  const types = fieldTypes(schema)
  for (const [name] of formulas) delete out[name]
  const plain = Object.fromEntries(Object.entries(out).filter(([k]) => !lines.some((l) => l.name === k)))
  const self = toCelRecord(plain, types, c.timeZone)
  for (const [name, s] of formulas) {
    try {
      const v = c.cel.evaluate(s['x-zeokeel-formula'] as string, { self, user: c.user, now: c.now })
      out[name] = toFieldValue(s, v)
    } catch {
      out[name] = undefined
    }
  }
  return out
}
