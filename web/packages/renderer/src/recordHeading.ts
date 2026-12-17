// 记录详情与表单页的页头信息（ADR-138）：关键字段摘要、空字段收起、新建 / 编辑页标题。
import type { UiManifest } from './manifest.ts'
import type { FieldMeta } from './schema.ts'

/** 值为空（未填写）：null、undefined、空串或空数组。 */
export function isBlankValue(v: unknown): boolean {
  return v === null || v === undefined || v === '' || (Array.isArray(v) && v.length === 0)
}

/** 按声明顺序把字段分为有值与空值两组（详情页空字段默认收起）。 */
export function splitBlankFields(
  fields: readonly FieldMeta[],
  record: Readonly<Record<string, unknown>>,
): { filled: FieldMeta[]; blank: FieldMeta[] } {
  const filled: FieldMeta[] = []
  const blank: FieldMeta[] = []
  for (const f of fields) (isBlankValue(record[f.name]) ? blank : filled).push(f)
  return { filled, blank }
}

/** 适合放在页头摘要里的字段类型：短、可一眼读懂（选项、人员、部门、金额、日期、百分比、关联）。 */
const HIGHLIGHT_TYPES: ReadonlySet<string> = new Set([
  'enum',
  'user',
  'department',
  'money',
  'percent',
  'date',
  'datetime',
  'ref',
])

/**
 * 详情页头的关键字段：按声明顺序取有值的选项 / 人员 / 金额 / 日期等字段，最多 max 个；
 * 标题字段、状态字段（已作为标题与状态标签显示）不重复。
 */
export function detailHighlights(
  fields: readonly FieldMeta[],
  record: Readonly<Record<string, unknown>>,
  exclude: { titleField?: string | undefined; stateField?: string | undefined },
  max = 4,
): FieldMeta[] {
  return fields
    .filter(
      (f) =>
        f.name !== exclude.titleField &&
        f.name !== exclude.stateField &&
        f.type !== undefined &&
        HIGHLIGHT_TYPES.has(f.type) &&
        !isBlankValue(record[f.name]),
    )
    .slice(0, max)
}

type Translate = (key: string, opts?: Record<string, unknown>) => string

/** 新建 / 编辑页的标题与面包屑末级："新建客户"、"编辑：甲公司"。 */
export function formHeading(
  t: Translate,
  p: { mode: 'create' | 'edit'; objectTitle: string; recordTitle?: string },
): { title: string; crumb: string } {
  if (p.mode === 'create')
    return { title: t('runtime.create', { object: p.objectTitle }), crumb: t('runtime.detail.newCrumb') }
  return {
    title: t('runtime.detail.editTitle', { title: p.recordTitle || p.objectTitle }),
    crumb: t('runtime.detail.editCrumb'),
  }
}

/** 记录的显示名（标题字段的文字）；没有标题字段或值为空时为空串。 */
export function plainRecordTitle(
  m: Pick<UiManifest, 'objects'>,
  object: string,
  record: Readonly<Record<string, unknown>>,
): string {
  const tf = m.objects[object]?.titleField
  const v = tf ? record[tf] : undefined
  return typeof v === 'string' || typeof v === 'number' ? String(v) : ''
}
