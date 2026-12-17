// View(pivot) 交叉表的数据转换（规格第 5.11 节、第 12.3.2 节，ADR-088）：
// 主查询一次 <obj>.aggregate（groupBy = 行 ∪ 列）；行合计、列合计、总计各另查一次，
// 使 avg / min / max / count_distinct 的合计按原始数据计算，而不是把单元格再加总。
import type { AggregateGroupBy, AggregateInput, AggregateMetric } from './aggregate.ts'
import { type DashboardContext, type GroupSpec, groupLabel, metricTitle, toNumber } from './dashboard.ts'

/** DSL View.spec.pivot（及仪表盘 pivot 部件的 pivot 配置）。 */
export interface PivotSpec {
  /** 行分组：1–2 个。 */
  rows: AggregateGroupBy[]
  /** 列分组：0–1 个。 */
  columns?: AggregateGroupBy[]
  /** 指标：1–4 个。 */
  metrics: AggregateMetric[]
  /** rows：每行的合计列；columns：每列的合计行。 */
  totals?: { rows?: boolean; columns?: boolean }
  /** 最多显示的列数（≤ 50，默认 20）。 */
  maxColumns?: number
}

export const PIVOT_LIMIT = 1000
export const DEFAULT_MAX_COLUMNS = 20
export const MAX_COLUMNS = 50

const groupSpec = (g: AggregateGroupBy): GroupSpec => (typeof g === 'string' ? { field: g } : { ...g })

export interface PivotQueries {
  main: AggregateInput
  /** 每行合计（按行分组）。 */
  rowTotals?: AggregateInput
  /** 每列合计（按列分组）。 */
  colTotals?: AggregateInput
  /** 总计（不分组）。 */
  grand?: AggregateInput
}

/** pivotQueries 得到交叉表需要的 aggregate 参数；filter 为视图过滤条件。 */
export function pivotQueries(p: PivotSpec, filter?: unknown): PivotQueries {
  const rows = p.rows.slice(0, 2)
  const cols = (p.columns ?? []).slice(0, 1)
  const q = (groupBy: AggregateGroupBy[]): AggregateInput => ({
    metrics: p.metrics,
    ...(groupBy.length > 0 ? { groupBy } : {}),
    ...(filter !== undefined && filter !== null ? { filter } : {}),
    limit: PIVOT_LIMIT,
  })
  const out: PivotQueries = { main: q([...rows, ...cols]) }
  const tr = !!p.totals?.rows && cols.length > 0
  const tc = !!p.totals?.columns
  if (tr) out.rowTotals = q(rows)
  if (tc && cols.length > 0) out.colTotals = q(cols)
  if (tc && (tr || cols.length === 0)) out.grand = q([])
  return out
}

type Item = Record<string, unknown>

export interface PivotResults {
  main: Item[]
  rowTotals?: Item[]
  colTotals?: Item[]
  grand?: Item[]
}

/** 行头或列头：每一级分组的原值与显示名。 */
export interface PivotHeader {
  key: string
  values: unknown[]
  labels: string[]
}

export interface PivotMatrix {
  rowFields: GroupSpec[]
  colField?: GroupSpec
  metrics: AggregateMetric[]
  rows: PivotHeader[]
  /** 没有列分组时为一个空列（key 为 ""）。 */
  columns: PivotHeader[]
  /** 因 maxColumns 截掉的列数。 */
  truncated: number
  hasRowTotals: boolean
  hasColumnTotals: boolean
  cells: Map<string, Item>
  rowTotals: Map<string, Item>
  colTotals: Map<string, Item>
  grand?: Item
}

const NULL_KEY = '\u0000'
const SEP = '\u0001'

/** keyOf 分组值的稳定键：关联、人员、部门取 id。 */
function keyOf(v: unknown): string {
  if (v === null || v === undefined) return NULL_KEY
  if (typeof v === 'object' && !Array.isArray(v) && 'id' in v) return String((v as { id: unknown }).id)
  return typeof v === 'string' ? v : JSON.stringify(v)
}

function headerOf(groups: GroupSpec[], item: Item, ctx: DashboardContext): PivotHeader {
  const values = groups.map((g) => item[g.field] ?? null)
  return {
    key: values.map(keyOf).join(SEP),
    values,
    labels: groups.map((g, i) => groupLabel(g, values[i], ctx)),
  }
}

/** 同级比较：空值在最后；枚举按声明顺序；数字按大小；其余按显示名（日期为 ISO 字符串，按原值）。 */
function compareLevel(g: GroupSpec, ctx: DashboardContext, a: unknown, al: string, b: unknown, bl: string): number {
  const an = a === null || a === undefined
  const bn = b === null || b === undefined
  if (an || bn) return an === bn ? 0 : an ? 1 : -1
  const f = ctx.fields.get(g.field)
  if (f && f.options.length > 0 && !g.trunc) {
    const order = (v: unknown) => {
      const i = f.options.findIndex((o) => o.value === String(v))
      return i < 0 ? Number.MAX_SAFE_INTEGER : i
    }
    const d = order(a) - order(b)
    if (d !== 0) return d
  }
  if (typeof a === 'number' && typeof b === 'number') return a - b
  if (typeof a === 'string' && typeof b === 'string' && (g.trunc || /^\d{4}-\d{2}-\d{2}/.test(a))) {
    return a < b ? -1 : a > b ? 1 : 0
  }
  return al.localeCompare(bl, ctx.fmt.locale, { numeric: true })
}

function sortHeaders(list: PivotHeader[], groups: GroupSpec[], ctx: DashboardContext): PivotHeader[] {
  return [...list].sort((x, y) => {
    for (let i = 0; i < groups.length; i++) {
      const g = groups[i] as GroupSpec
      const d = compareLevel(g, ctx, x.values[i], x.labels[i] ?? '', y.values[i], y.labels[i] ?? '')
      if (d !== 0) return d
    }
    return 0
  })
}

/** buildPivot 把聚合结果构造为交叉表。 */
export function buildPivot(p: PivotSpec, r: PivotResults, ctx: DashboardContext): PivotMatrix {
  const rowFields = p.rows.slice(0, 2).map(groupSpec)
  const colSpec = (p.columns ?? []).slice(0, 1).map(groupSpec)[0]
  const colFields = colSpec ? [colSpec] : []
  const rowMap = new Map<string, PivotHeader>()
  const colMap = new Map<string, PivotHeader>()
  const cells = new Map<string, Item>()
  for (const it of r.main) {
    const rh = headerOf(rowFields, it, ctx)
    const ch = headerOf(colFields, it, ctx)
    if (!rowMap.has(rh.key)) rowMap.set(rh.key, rh)
    if (!colMap.has(ch.key)) colMap.set(ch.key, ch)
    cells.set(rh.key + SEP + SEP + ch.key, it)
  }
  const max = Math.min(Math.max(1, p.maxColumns ?? DEFAULT_MAX_COLUMNS), MAX_COLUMNS)
  const allCols = colSpec ? sortHeaders([...colMap.values()], colFields, ctx) : [{ key: '', values: [], labels: [] }]
  const columns = allCols.slice(0, max)
  const index = (list: Item[] | undefined, groups: GroupSpec[]) => {
    const m = new Map<string, Item>()
    for (const it of list ?? []) m.set(headerOf(groups, it, ctx).key, it)
    return m
  }
  const grand = r.grand?.[0]
  return {
    rowFields,
    ...(colSpec ? { colField: colSpec } : {}),
    metrics: p.metrics,
    rows: sortHeaders([...rowMap.values()], rowFields, ctx),
    columns,
    truncated: allCols.length - columns.length,
    hasRowTotals: r.rowTotals !== undefined,
    hasColumnTotals: r.colTotals !== undefined || (!colSpec && r.grand !== undefined),
    cells,
    rowTotals: index(r.rowTotals, rowFields),
    colTotals: colSpec ? index(r.colTotals, colFields) : new Map(grand ? [['', grand]] : []),
    ...(grand ? { grand } : {}),
  }
}

/**
 * pivotValue 取一个值：row、col 都给出为单元格；只给 row 为行合计；只给 col 为列合计；都省略为总计。
 */
export function pivotValue(
  p: PivotMatrix,
  row: PivotHeader | undefined,
  col: PivotHeader | undefined,
  as: string,
): unknown {
  let it: Item | undefined
  if (row && col) it = p.cells.get(row.key + SEP + SEP + col.key)
  else if (row) it = p.rowTotals.get(row.key)
  else if (col) it = p.colTotals.get(col.key)
  else it = p.grand
  return it?.[as] ?? undefined
}

/** rowSpans 两级行头时第一级的合并行数（被合并的行为 0）；一级行头时全为 1。 */
export function rowSpans(p: PivotMatrix): number[] {
  const out = p.rows.map(() => 1)
  if (p.rowFields.length < 2) return out
  let start = 0
  for (let i = 1; i <= p.rows.length; i++) {
    const prev = p.rows[i - 1]?.key.split(SEP)[0]
    const cur = p.rows[i]?.key.split(SEP)[0]
    if (i === p.rows.length || cur !== prev) {
      out[start] = i - start
      for (let k = start + 1; k < i; k++) out[k] = 0
      start = i
    }
  }
  return out
}

/** pivotColumnTitle 列标题：列值（多个指标时为 "列值 · 指标"）；没有列分组时为指标名。 */
export function pivotColumnTitle(p: PivotMatrix, col: PivotHeader, m: AggregateMetric, ctx: DashboardContext): string {
  const label = col.labels[0]
  if (label === undefined) return metricTitle(m, ctx)
  return p.metrics.length > 1 ? `${label} · ${metricTitle(m, ctx)}` : label
}

function csvText(s: string): string {
  const safe = /^[=+\-@\t\r]/.test(s) ? `'${s}` : s
  return /[",\r\n]/.test(safe) ? `"${safe.replaceAll('"', '""')}"` : safe
}

function csvNumber(v: unknown): string {
  if (v === null || v === undefined) return ''
  if (typeof v === 'string') return toNumber(v) === null ? csvText(v) : v
  const n = toNumber(v)
  return n === null ? '' : String(n)
}

/** pivotCsv 导出交叉表（UTF-8 带 BOM，Excel 可直接打开）：数值为原值，不带千分位。 */
export function pivotCsv(p: PivotMatrix, ctx: DashboardContext, labels: { total: string }): string {
  const head = p.rowFields.map((g) => csvText(ctx.fields.get(g.field)?.title ?? g.field))
  for (const c of p.columns) for (const m of p.metrics) head.push(csvText(pivotColumnTitle(p, c, m, ctx)))
  if (p.hasRowTotals) {
    for (const m of p.metrics)
      head.push(csvText(p.metrics.length > 1 ? `${labels.total} · ${metricTitle(m, ctx)}` : labels.total))
  }
  const lines = [head.join(',')]
  for (const r of p.rows) {
    const cells = r.labels.map(csvText)
    for (const c of p.columns) for (const m of p.metrics) cells.push(csvNumber(pivotValue(p, r, c, m.as)))
    if (p.hasRowTotals) for (const m of p.metrics) cells.push(csvNumber(pivotValue(p, r, undefined, m.as)))
    lines.push(cells.join(','))
  }
  if (p.hasColumnTotals) {
    const cells = p.rowFields.map((_, i) => (i === 0 ? csvText(labels.total) : ''))
    for (const c of p.columns) for (const m of p.metrics) cells.push(csvNumber(pivotValue(p, undefined, c, m.as)))
    if (p.hasRowTotals) for (const m of p.metrics) cells.push(csvNumber(pivotValue(p, undefined, undefined, m.as)))
    lines.push(cells.join(','))
  }
  return `﻿${lines.join('\r\n')}`
}
