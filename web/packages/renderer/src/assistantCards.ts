// 对话卡片（第 21.3.4 节，ADR-275、276）的纯逻辑：记录卡片的标题与关键字段、列表卡片的查询参数与 "在应用中查看全部"
// 地址、图表卡片的聚合参数与表格版本 / 复制数据。卡片内容以员工本人身份实时读取，这里只决定读什么、怎么显示。
import { isUuid } from '@zeokeel/api-client'
import type { AggregateInput } from './aggregate.ts'
import { type FormatOptions, formatValue } from './format.ts'
import type { UiManifest } from './manifest.ts'
import { type FieldMeta, fieldsOf, listColumns } from './schema.ts'

export interface RecordCardSpec {
  /** 标题字段（对象 titleField，没有时为第一个文本列）。 */
  titleField?: string
  titleMeta?: FieldMeta
  /** 状态字段（状态机字段），显示为彩色标签。 */
  state?: FieldMeta
  /** 关键字段：列表列中除标题与状态外的前 max 个可读字段。 */
  fields: FieldMeta[]
  /** 需要 expand 的关联字段（显示关联记录标题）。 */
  expand: string[]
}

/** recordCardSpec：对象不存在或无权读取时返回 undefined。 */
export function recordCardSpec(m: UiManifest, object: string, max = 5): RecordCardSpec | undefined {
  const o = Object.hasOwn(m.objects, object) ? m.objects[object] : undefined
  if (!o) return undefined
  const all = fieldsOf(o.schema)
  const cols = listColumns(o.schema, 12)
  const titleField =
    (o.titleField && all.some((f) => f.name === o.titleField) ? o.titleField : undefined) ??
    cols.find((f) => f.type === 'text')?.name
  const smField = o.stateMachine?.field
  const state = smField ? all.find((f) => f.name === smField && f.type === 'enum') : undefined
  const fields = cols
    .filter((f) => f.name !== titleField && f.name !== state?.name && f.name !== 'id' && f.type !== 'json')
    .slice(0, max)
  const expand = fields.filter((f) => f.type === 'ref').map((f) => f.name)
  const titleMeta = all.find((f) => f.name === titleField)
  return {
    ...(titleField ? { titleField } : {}),
    ...(titleMeta ? { titleMeta } : {}),
    ...(state ? { state } : {}),
    fields,
    expand,
  }
}

export function recordCardTitle(row: Record<string, unknown>, spec: RecordCardSpec, fmt: FormatOptions): string {
  if (!spec.titleField) return ''
  const v = row[spec.titleField]
  if (v === null || v === undefined) return ''
  return spec.titleMeta ? formatValue(spec.titleMeta, v, fmt) : typeof v === 'string' ? v : String(v)
}

export interface CardFieldValue {
  name: string
  title: string
  text: string
}

/** cardFieldValues：关键字段的显示文字；空值与仍是 ID（人员 / 部门 / 关联未解析出名称）的字段不显示（界面不出现 ID）。 */
export function cardFieldValues(
  row: Record<string, unknown>,
  spec: RecordCardSpec,
  fmt: FormatOptions,
): CardFieldValue[] {
  const out: CardFieldValue[] = []
  for (const f of spec.fields) {
    const v = row[f.name]
    if (v === null || v === undefined || v === '') continue
    const text = formatValue(f, v, fmt).trim()
    if (!text || isUuid(text)) continue
    out.push({ name: f.name, title: f.title, text })
  }
  return out
}

/** listCardQueryArgs：以员工身份按 id 重新查询列表卡片的前几条。 */
export function listCardQueryArgs(spec: RecordCardSpec, ids: readonly string[]): Record<string, unknown> {
  const fields = ['id', ...(spec.titleField ? [spec.titleField] : []), ...(spec.state ? [spec.state.name] : [])]
  for (const f of spec.fields) if (!fields.includes(f.name)) fields.push(f.name)
  const out: Record<string, unknown> = {
    fields,
    limit: 5,
    filter: { field: 'id', op: 'in', value: [...ids].slice(0, 5) },
  }
  if (spec.expand.length > 0) out.expand = spec.expand.slice(0, 5)
  return out
}

/** "在应用中查看全部"：带助理的查询条件（列表页据 ?filter= 筛选并提示可清除）。 */
export function listCardHref(app: string, object: string, filter?: unknown, base = ''): string {
  const p = `${base}/a/${encodeURIComponent(app)}/objects/${encodeURIComponent(object)}`
  return filter === undefined || filter === null ? p : `${p}?filter=${encodeURIComponent(JSON.stringify(filter))}`
}

/** 地址里的 ?filter=（JSON）；不合法时 undefined。 */
export function filterFromSearch(search: URLSearchParams): unknown {
  const raw = search.get('filter')
  if (!raw) return undefined
  try {
    const v: unknown = JSON.parse(raw)
    return v !== null && typeof v === 'object' ? v : undefined
  } catch {
    return undefined
  }
}

/** 聚合卡片的 aggregate（运行时已校验）转为 AggregateInput。 */
export function aggregateCardInput(a: { groupBy: unknown[]; metrics: { fn: string; field?: string; as: string }[] }) {
  return { groupBy: a.groupBy, metrics: a.metrics } as unknown as AggregateInput
}

/** 柱状 / 折线只画第一个指标：多个指标量纲不同（金额与条数）时同轴会看不清；表格仍列出全部指标。 */
export function chartInputOf(input: AggregateInput): AggregateInput {
  return input.metrics.length > 1 ? { ...input, metrics: input.metrics.slice(0, 1) } : input
}

export interface ChartTableColumn {
  key: string
  title: string
  numeric: boolean
}

/** present_chart 数据的表格版本：第一列类目，其后每个系列一列（带单位）。 */
export function modelChartTable(
  data: { categories: string[]; series: { name: string; values: (number | null)[] }[] },
  o: { label: string; locale: string; unit?: string },
): { columns: ChartTableColumn[]; rows: Record<string, string>[] } {
  const nf = new Intl.NumberFormat(o.locale, { maximumFractionDigits: 2 })
  const columns: ChartTableColumn[] = [
    { key: 'c', title: o.label, numeric: false },
    ...data.series.map((s, i) => ({ key: `s${i}`, title: o.unit ? `${s.name}（${o.unit}）` : s.name, numeric: true })),
  ]
  const rows = data.categories.map((c, ri) => {
    const row: Record<string, string> = { key: String(ri), c }
    data.series.forEach((s, si) => {
      const v = s.values[ri]
      row[`s${si}`] = typeof v === 'number' ? nf.format(v) : '—'
    })
    return row
  })
  return { columns, rows }
}

/** 复制数据：制表符分隔（粘贴到表格软件即成表格）。 */
export function chartTsv(columns: readonly ChartTableColumn[], rows: readonly Record<string, string>[]): string {
  const clean = (s: string) => s.replace(/[\t\r\n]+/g, ' ')
  return [
    columns.map((c) => clean(c.title)).join('\t'),
    ...rows.map((r) => columns.map((c) => clean(r[c.key] ?? '')).join('\t')),
  ].join('\n')
}
