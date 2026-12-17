// View(dashboard) 的数据转换（规格第 5.11 节、第 7.4 节、第 12.3.2 节）：
// 每个 widget 调用一次 <obj>.aggregate，结果转换为指标值、类目数据、扇区或表格。
import { isRecord } from '@zeokeel/api-client'
import type { AggregateFn, AggregateInput, AggregateMetric, AggregateTrunc } from './aggregate.ts'
import { type FormatOptions, formatMoney, formatValue } from './format.ts'
import type { FieldMeta } from './schema.ts'

export type WidgetType = 'metric' | 'bar' | 'line' | 'pie' | 'table' | 'pivot'

/** 与 @zeokeel/charts 的 CategoryData / Slice 结构一致。 */
export interface CategoryData {
  categories: string[]
  series: { name: string; values: (number | null)[] }[]
}
export interface Slice {
  name: string
  value: number
}

export interface DashboardLabels {
  /** 空分组值 */
  empty: string
  /** 合并后的其余系列 / 扇区 */
  other: string
  /** 无字段 count 的显示名 */
  count: string
  fn: Record<AggregateFn, string>
}

export interface DashboardContext {
  /** 当前用户可读的字段（fieldsOf 的结果）。 */
  fields: ReadonlyMap<string, FieldMeta>
  fmt: FormatOptions
  labels: DashboardLabels
}

/** 分类调色板容量（@zeokeel/charts PALETTE_SIZE）：超出的系列合并或截断，不生成新色。 */
const MAX_SERIES = 8
const ADDITIVE: ReadonlySet<AggregateFn> = new Set(['count', 'sum'])

/** widgetArgs 得到 widget 的 aggregate 参数；视图的默认过滤（spec.filter）与 widget 自身的过滤用 and 合并。 */
export function widgetArgs(aggregate: unknown, viewFilter?: unknown): AggregateInput {
  if (!isRecord(aggregate) || !Array.isArray(aggregate.metrics) || aggregate.metrics.length === 0) {
    throw new Error('widget 的 aggregate 缺少 metrics')
  }
  const out = { ...aggregate } as unknown as AggregateInput
  const own = aggregate.filter
  if (viewFilter && own) out.filter = { and: [viewFilter, own] }
  else if (viewFilter) out.filter = viewFilter
  return out
}

export interface GroupSpec {
  field: string
  trunc?: AggregateTrunc
}

export function groupSpecs(input: AggregateInput): GroupSpec[] {
  return (input.groupBy ?? []).map((g) => (typeof g === 'string' ? { field: g } : { ...g }))
}

const DATE = /^(\d{4})-(\d{2})-(\d{2})/

/** truncLabel 显示日期截断后的分组值（后端返回截断后的日期 YYYY-MM-DD，按应用时区截断，这里不再换算时区）。 */
export function truncLabel(v: string, trunc: AggregateTrunc, locale: string): string {
  const m = DATE.exec(v)
  if (!m) return v
  const d = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])))
  const f = (o: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat(locale, { ...o, timeZone: 'UTC' }).format(d)
  switch (trunc) {
    case 'year':
      return m[1] ?? v
    case 'quarter':
      return `${m[1]} Q${Math.floor((Number(m[2]) - 1) / 3) + 1}`
    case 'month':
      return f({ year: 'numeric', month: '2-digit' })
    default:
      return f({ year: 'numeric', month: '2-digit', day: '2-digit' })
  }
}

/** groupLabel 显示分组值：空值、日期截断、关联标题、枚举标题与字段格式。 */
export function groupLabel(g: GroupSpec, v: unknown, ctx: DashboardContext): string {
  if (v === null || v === undefined) return ctx.labels.empty
  if (g.trunc && typeof v === 'string') return truncLabel(v, g.trunc, ctx.fmt.locale)
  if (isRecord(v) && 'id' in v) return typeof v.title === 'string' && v.title ? v.title : String(v.id ?? '')
  const f = ctx.fields.get(g.field)
  const s = f ? formatValue(f, v, ctx.fmt) : String(v)
  return s === '' ? ctx.labels.empty : s
}

export function metricTitle(m: AggregateMetric, ctx: DashboardContext): string {
  if (m.fn === 'count' && !m.field) return ctx.labels.count
  const name = m.field ? (ctx.fields.get(m.field)?.title ?? m.as) : m.as
  return `${name}（${ctx.labels.fn[m.fn]}）`
}

export function toNumber(v: unknown): number | null {
  if (typeof v === 'number') return Number.isFinite(v) ? v : null
  if (typeof v === 'string' && v.trim() !== '') {
    const n = Number(v)
    return Number.isFinite(n) ? n : null
  }
  return null
}

/** formatMetric 格式化指标值：sum / min / max 沿用字段的格式（金额、小数精度），计数为整数，平均至多两位小数。 */
export function formatMetric(m: AggregateMetric, v: unknown, ctx: DashboardContext): string {
  if (v === null || v === undefined) return '—'
  const f = m.field ? ctx.fields.get(m.field) : undefined
  if (f && (m.fn === 'sum' || m.fn === 'min' || m.fn === 'max')) return formatValue(f, v, ctx.fmt)
  const n = toNumber(v)
  if (n === null) return String(v)
  const digits = m.fn === 'count' || m.fn === 'count_distinct' ? 0 : 2
  return new Intl.NumberFormat(ctx.fmt.locale, { maximumFractionDigits: digits }).format(n)
}

/**
 * kpiText：指标卡的显示文字（ADR-128）。没有匹配记录时，计数与合计是计算结果 0（显示 0 / ¥0.00）；
 * 平均、最小、最大无法计算，显示 "—"（卡内另有 "暂无数据" 说明）。
 */
export function kpiText(m: AggregateMetric, v: unknown, ctx: DashboardContext): string {
  if ((v === null || v === undefined) && (m.fn === 'count' || m.fn === 'count_distinct' || m.fn === 'sum')) {
    return formatMetric(m, m.fn === 'sum' && m.field && ctx.fields.get(m.field) ? '0' : 0, ctx)
  }
  return formatMetric(m, v, ctx)
}

/** metricValue 取指标卡的值：第一行的第一个指标。 */
export function metricValue(input: AggregateInput, items: Record<string, unknown>[]): unknown {
  const m = input.metrics[0]
  const row = items[0]
  if (!m || !row) return null
  return row[m.as] ?? null
}

/** 按出现顺序去重（保留后端排序）。 */
function distinct(values: string[]): string[] {
  return [...new Set(values)]
}

/** categoryData 把聚合结果转换为柱状图 / 折线图的数据。 */
export function categoryData(
  input: AggregateInput,
  items: Record<string, unknown>[],
  ctx: DashboardContext,
): CategoryData {
  const groups = groupSpecs(input)
  const g0 = groups[0]
  const g1 = groups[1]
  const catOf = (row: Record<string, unknown>) => (g0 ? groupLabel(g0, row[g0.field], ctx) : '')
  const categories = distinct(items.map(catOf))
  const index = new Map(categories.map((c, i) => [c, i]))
  const first = input.metrics[0]
  if (g1 && first) {
    const names = distinct(items.map((r) => groupLabel(g1, r[g1.field], ctx)))
    const additive = ADDITIVE.has(first.fn)
    const overflow = names.length > MAX_SERIES
    const kept = overflow ? names.slice(0, MAX_SERIES - (additive ? 1 : 0)) : names
    const series = kept.map((name) => ({ name, values: categories.map(() => null as number | null) }))
    const pos = new Map(kept.map((n, i) => [n, i]))
    const other =
      overflow && additive ? { name: ctx.labels.other, values: categories.map(() => null as number | null) } : undefined
    for (const r of items) {
      const ci = index.get(catOf(r)) ?? 0
      const v = toNumber(r[first.as])
      const si = pos.get(groupLabel(g1, r[g1.field], ctx))
      if (si !== undefined) {
        const s = series[si]
        if (s) s.values[ci] = v
      } else if (other && v !== null) {
        other.values[ci] = (other.values[ci] ?? 0) + v
      }
    }
    return { categories, series: other ? [...series, other] : series }
  }
  return {
    categories,
    series: input.metrics.slice(0, MAX_SERIES).map((m) => {
      const values: (number | null)[] = categories.map(() => null)
      for (const r of items) values[index.get(catOf(r)) ?? 0] = toNumber(r[m.as])
      return { name: metricTitle(m, ctx), values }
    }),
  }
}

/** slices 把聚合结果转换为饼图扇区：超过 8 个时保留最大的 7 个，其余合并为 "其他"。 */
export function slices(input: AggregateInput, items: Record<string, unknown>[], ctx: DashboardContext): Slice[] {
  const g0 = groupSpecs(input)[0]
  const m = input.metrics[0]
  if (!m) return []
  const all: Slice[] = []
  for (const r of items) {
    const value = toNumber(r[m.as])
    if (value === null) continue
    all.push({ name: g0 ? groupLabel(g0, r[g0.field], ctx) : metricTitle(m, ctx), value })
  }
  if (all.length <= MAX_SERIES) return all
  const sorted = [...all].sort((a, b) => b.value - a.value)
  const rest = sorted.slice(MAX_SERIES - 1).reduce((s, x) => s + x.value, 0)
  return [...sorted.slice(0, MAX_SERIES - 1), { name: ctx.labels.other, value: rest }]
}

export interface TableColumn {
  key: string
  title: string
  numeric: boolean
}

/** tableData 把聚合结果转换为表格：列 = 分组字段 + 指标，单元格为格式化文本。 */
export function tableData(input: AggregateInput, items: Record<string, unknown>[], ctx: DashboardContext) {
  const groups = groupSpecs(input)
  const columns: TableColumn[] = [
    ...groups.map((g) => ({ key: g.field, title: ctx.fields.get(g.field)?.title ?? g.field, numeric: false })),
    ...input.metrics.map((m) => ({ key: m.as, title: metricTitle(m, ctx), numeric: true })),
  ]
  const rows = items.map((r, i) => {
    const row: Record<string, string> = { key: String(i) }
    for (const g of groups) row[g.field] = groupLabel(g, r[g.field], ctx)
    for (const m of input.metrics) row[m.as] = formatMetric(m, r[m.as], ctx)
    return row
  })
  return { columns, rows }
}

/** dashboardLayout：栅格宽度（antd Col 的响应式断点）。 */
export function dashboardLayout(type: WidgetType): { xs: number; sm?: number; lg?: number } {
  switch (type) {
    case 'metric':
      return { xs: 24, sm: 12, lg: 6 }
    case 'table':
    case 'pivot':
      return { xs: 24 }
    default:
      return { xs: 24, lg: 12 }
  }
}

export type ColLayout = { xs: number; sm?: number; lg?: number }

const isChart = (t: WidgetType) => t === 'bar' || t === 'line' || t === 'pie'

/**
 * dashboardLayouts：按整个仪表盘计算栅格，使每行铺满、右侧不留空：
 * 连续指标卡每行至多 4 个，余下的平分一行；连续图表两两并排，落单的占整行；表格整行。小屏一律整行。
 */
export function dashboardLayouts(types: readonly WidgetType[]): ColLayout[] {
  const out: ColLayout[] = []
  let i = 0
  while (i < types.length) {
    const t = types[i] as WidgetType
    let j = i
    const same = (x: WidgetType | undefined) =>
      x !== undefined && (t === 'metric' ? x === 'metric' : isChart(t) && isChart(x))
    if (t === 'table' || t === 'pivot') {
      out.push({ xs: 24 })
      i++
      continue
    }
    while (same(types[j])) j++
    const n = j - i
    const per = t === 'metric' ? 4 : 2
    for (let k = 0; k < n; k++) {
      const rowStart = k - (k % per)
      const inRow = Math.min(per, n - rowStart)
      const lg = 24 / inRow
      out.push(t === 'metric' ? { xs: 24, sm: inRow === 1 ? 24 : 12, lg } : { xs: 24, lg })
    }
    i = j
  }
  return out
}

export interface FilterSummaryOptions {
  fields: ReadonlyMap<string, FieldMeta>
  fmt: FormatOptions
  /** 操作符的显示名（view.op.*）。 */
  op: (op: string) => string
  and: string
  or: string
  not: string
}

/**
 * filterSummary：把视图的过滤条件（第 7.2.1 节）写成一句话，例如 "状态 不等于 已报废"。
 * 仪表盘按视图过滤统计时在标题下说明统计范围，避免合计与记录总数对不上却没有解释。
 */
export function filterSummary(filter: unknown, o: FilterSummaryOptions): string | undefined {
  if (!isRecord(filter)) return undefined
  const join = (xs: unknown, sep: string) =>
    Array.isArray(xs)
      ? xs
          .map((x) => filterSummary(x, o))
          .filter((x): x is string => !!x)
          .join(` ${sep} `) || undefined
      : undefined
  if ('and' in filter) return join(filter.and, o.and)
  if ('or' in filter) return join(filter.or, o.or)
  if ('not' in filter) {
    const inner = filterSummary(filter.not, o)
    return inner ? `${o.not}（${inner}）` : undefined
  }
  if (typeof filter.field !== 'string' || typeof filter.op !== 'string') return undefined
  const f = o.fields.get(filter.field)
  const show = (v: unknown) => (f ? formatValue(f, v, o.fmt) || String(v) : String(v))
  const head = `${f?.title ?? filter.field} ${o.op(filter.op)}`
  if (filter.op === 'is_null' || filter.value === undefined) return head
  const v = filter.value
  return `${head} ${Array.isArray(v) ? v.map(show).join('、') : show(v)}`
}

// ---------- 部件对象与多来源部件（ADR-088） ----------

/** 多来源部件的一个来源。 */
export interface WidgetSource {
  object: string
  aggregate: unknown
}

/** 计算列：CEL 表达式，变量为各来源的指标别名（double）。 */
export interface ComputedColumn {
  as: string
  title: string
  expr: string
  format?: 'number' | 'percent' | 'money'
}

/** widgetObject：部件统计的对象（缺省为视图对象）。 */
export function widgetObject(w: { object?: string | undefined }, viewObject: string): string {
  return w.object ?? viewObject
}

/** sourceArgs：来源的 aggregate 参数；视图过滤只与视图对象的来源合并。 */
export function sourceArgs(src: WidgetSource, viewObject: string, viewFilter?: unknown): AggregateInput {
  return widgetArgs(src.aggregate, src.object === viewObject ? viewFilter : undefined)
}

export interface JoinInput {
  alias: string
  input: AggregateInput
  items: Record<string, unknown>[]
  /** 来源对象的字段（显示 join 值与指标名）。 */
  ctx: DashboardContext
}

export interface JoinedRow {
  key: string
  value: unknown
  label: string
  /** 指标别名与计算列 → 值（指标为后端原值，计算列为数字或 null）。 */
  values: Record<string, unknown>
}

export interface Joined {
  rows: JoinedRow[]
}

const joinKey = (v: unknown): string => {
  if (v === null || v === undefined) return '\u0000'
  if (isRecord(v) && 'id' in v) return String(v.id)
  return String(v)
}

/**
 * joinSources 按 join 字段把各来源的分组结果合并为一张表（按出现顺序），再求计算列。
 * 计算列中缺少的指标按 0 代入（例如某部门本月没有报销）；表达式出错时为 null。
 */
export function joinSources(
  sources: readonly JoinInput[],
  join: string,
  computed: readonly ComputedColumn[] | undefined,
  evaluate: (expr: string, vars: Record<string, number>) => number | null,
): Joined {
  const byKey = new Map<string, JoinedRow>()
  for (const s of sources) {
    const g = groupSpecs(s.input).find((x) => x.field === join) ?? { field: join }
    for (const it of s.items) {
      const v = it[join] ?? null
      const key = joinKey(v)
      let row = byKey.get(key)
      if (!row) {
        row = { key, value: v, label: groupLabel(g, v, s.ctx), values: {} }
        byKey.set(key, row)
      } else if (!(isRecord(row.value) && 'title' in row.value) && isRecord(v) && 'title' in v) {
        // 有一个来源带了显示名（关联字段 expand）时用它
        row.value = v
        row.label = groupLabel(g, v, s.ctx)
      }
      for (const m of s.input.metrics) row.values[m.as] = it[m.as]
    }
  }
  const names = sources.flatMap((s) => s.input.metrics.map((m) => m.as))
  const rows = [...byKey.values()]
  for (const r of rows) {
    const vars: Record<string, number> = {}
    for (const n of names) vars[n] = toNumber(r.values[n]) ?? 0
    for (const c of computed ?? []) r.values[c.as] = evaluate(c.expr, vars)
  }
  return { rows }
}

/** formatComputed 按计算列的 format 显示。 */
export function formatComputed(c: ComputedColumn, v: unknown, ctx: DashboardContext): string {
  const n = toNumber(v)
  if (n === null) return '—'
  switch (c.format) {
    case 'percent':
      return new Intl.NumberFormat(ctx.fmt.locale, { style: 'percent', maximumFractionDigits: 1 }).format(n)
    case 'money':
      return formatMoney(n.toFixed(2), { locale: ctx.fmt.locale })
    default:
      return new Intl.NumberFormat(ctx.fmt.locale, { maximumFractionDigits: 2 }).format(n)
  }
}

/** multiTableData：多来源部件的表格（join 列 + 各来源指标 + 计算列）。 */
export function multiTableData(
  j: Joined,
  sources: readonly JoinInput[],
  computed: readonly ComputedColumn[] | undefined,
  join: string,
  ctx: DashboardContext,
) {
  const joinTitle =
    sources.map((s) => s.ctx.fields.get(join)?.title).find((t) => !!t) ?? ctx.fields.get(join)?.title ?? join
  const columns: TableColumn[] = [
    { key: join, title: joinTitle, numeric: false },
    ...sources.flatMap((s) => s.input.metrics.map((m) => ({ key: m.as, title: metricTitle(m, s.ctx), numeric: true }))),
    ...(computed ?? []).map((c) => ({ key: c.as, title: c.title, numeric: true })),
  ]
  const rows = j.rows.map((r) => {
    const row: Record<string, string> = { key: r.key, [join]: r.label }
    for (const s of sources) for (const m of s.input.metrics) row[m.as] = formatMetric(m, r.values[m.as], s.ctx)
    for (const c of computed ?? []) row[c.as] = formatComputed(c, r.values[c.as], ctx)
    return row
  })
  return { columns, rows }
}

/** multiCategoryData：多来源部件的柱状图 / 折线图数据（类目为 join 值，每个指标、计算列一个系列）。 */
export function multiCategoryData(
  j: Joined,
  sources: readonly JoinInput[],
  computed: readonly ComputedColumn[] | undefined,
  _ctx: DashboardContext,
): CategoryData {
  const series = [
    ...sources.flatMap((s) =>
      s.input.metrics.map((m) => ({
        name: metricTitle(m, s.ctx),
        values: j.rows.map((r) => toNumber(r.values[m.as])),
      })),
    ),
    ...(computed ?? []).map((c) => ({ name: c.title, values: j.rows.map((r) => toNumber(r.values[c.as])) })),
  ]
  return { categories: j.rows.map((r) => r.label), series: series.slice(0, MAX_SERIES) }
}
