// 对话卡片（第 21.3.4 节，ADR-275～278）：tool_result.card 中的图表数据与 tool_result.form 的表单。
// 记录 / 列表卡片只带标识（界面以员工本人身份实时读取内容）；图表卡片带聚合行或助理整理的数据；表单带 JSON Schema。

import { isRecord, asString as str } from './json.ts'

export type ThreadChartKind = 'metric' | 'bar' | 'line' | 'pie' | 'table'

export interface ThreadChartMetric {
  fn: string
  field?: string
  as: string
}

export interface ThreadChart {
  /** aggregate：应用统计结果（按应用字段业务化）；model：助理用 present_chart 整理的数据。 */
  source: 'aggregate' | 'model'
  kind: ThreadChartKind
  aggregate?: { groupBy: unknown[]; metrics: ThreadChartMetric[] }
  items?: Record<string, unknown>[]
  /** 聚合结果超过 50 行时只带前 50 行。 */
  truncated?: boolean
  title?: string
  data?: { categories: string[]; series: { name: string; values: (number | null)[] }[] }
  unit?: string
  note?: string
}

const KINDS: ReadonlySet<string> = new Set(['metric', 'bar', 'line', 'pie', 'table'])

/** 解析图表卡片（card.type = chart）；不完整时返回 undefined（界面不显示卡片）。 */
export function parseThreadChart(raw: unknown): ThreadChart | undefined {
  if (!isRecord(raw)) return undefined
  const kind = str(raw.chart)
  if (!kind || !KINDS.has(kind)) return undefined
  if (raw.source === 'model') {
    const d = raw.data
    if (!isRecord(d) || !Array.isArray(d.categories) || !Array.isArray(d.series)) return undefined
    const categories = d.categories.map((c) => str(c) ?? String(c ?? ''))
    const series = d.series.flatMap((s) =>
      isRecord(s) && Array.isArray(s.values)
        ? [
            {
              name: str(s.name) ?? '',
              values: s.values.map((v) => (typeof v === 'number' && Number.isFinite(v) ? v : null)),
            },
          ]
        : [],
    )
    if (categories.length === 0 || series.length === 0) return undefined
    const title = str(raw.title)?.trim()
    return {
      source: 'model',
      kind: kind as ThreadChartKind,
      ...(title ? { title } : {}),
      data: { categories, series },
      ...(str(raw.unit)?.trim() ? { unit: str(raw.unit)?.trim() as string } : {}),
      ...(str(raw.note)?.trim() ? { note: str(raw.note)?.trim() as string } : {}),
    }
  }
  if (raw.source !== 'aggregate' || !isRecord(raw.aggregate)) return undefined
  const metrics = Array.isArray(raw.aggregate.metrics)
    ? raw.aggregate.metrics.flatMap((m) => {
        if (!isRecord(m)) return []
        const fn = str(m.fn)
        const as = str(m.as)
        if (!fn || !as) return []
        const field = str(m.field)
        return [{ fn, ...(field ? { field } : {}), as }]
      })
    : []
  if (metrics.length === 0) return undefined
  const groupBy = Array.isArray(raw.aggregate.groupBy) ? raw.aggregate.groupBy : []
  const items = Array.isArray(raw.items) ? raw.items.filter(isRecord) : []
  return {
    source: 'aggregate',
    kind: kind as ThreadChartKind,
    aggregate: { groupBy, metrics },
    items,
    ...(raw.truncated === true ? { truncated: true } : {}),
  }
}

/** 助理请员工填写的表单（present_form，ADR-277）。 */
export interface ThreadForm {
  id: string
  title: string
  description?: string
  /** JSON Schema（与应用表单同一渲染组件）。 */
  schema: Record<string, unknown>
  values?: Record<string, unknown>
  submitLabel?: string
  /** 表单为哪个操作收集信息（业务名称）。 */
  capabilityTitle?: string
}

export function parseThreadForm(raw: unknown): ThreadForm | undefined {
  if (!isRecord(raw)) return undefined
  const id = str(raw.id)?.trim()
  const title = str(raw.title)?.trim()
  if (!id || !title || !isRecord(raw.schema) || !isRecord(raw.schema.properties)) return undefined
  const out: ThreadForm = { id, title, schema: raw.schema }
  for (const k of ['description', 'submitLabel', 'capabilityTitle'] as const) {
    const v = str(raw[k])?.trim()
    if (v) out[k] = v
  }
  if (isRecord(raw.values)) out.values = raw.values
  return out
}

/** "不填了" 的回答值（ADR-277）。 */
export const FORM_DECLINED = { declined: true } as const

export function formDeclined(v: unknown): boolean {
  return isRecord(v) && v.declined === true && Object.keys(v).length === 1
}

/** 表单提交后的摘要：按表单字段顺序列出已填字段的标题（"客户名称 · 等级"），不显示取值。 */
export function formAnswerSummary(form: Pick<ThreadForm, 'schema'>, data: Readonly<Record<string, unknown>>): string {
  const props = (isRecord(form.schema.properties) ? form.schema.properties : {}) as Record<string, unknown>
  const filled = (v: unknown) => v !== undefined && v !== null && v !== '' && !(Array.isArray(v) && v.length === 0)
  const keys = [...Object.keys(props), ...Object.keys(data).filter((k) => !(k in props))]
  return keys
    .filter((k) => filled(data[k]))
    .map((k) => {
      const p = props[k]
      return isRecord(p) && typeof p.title === 'string' && p.title !== '' ? p.title : k
    })
    .join(' · ')
}
