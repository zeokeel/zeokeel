// 视图编辑（规格第 5.11 节）：类型、专属配置、过滤、排序、动作按钮。
import type { ObjectResource, ViewResource, ViewTypes } from '@zeokeel/schema-types'
import { fieldsOf } from './object.ts'
import type { YamlDoc } from './source.ts'
import { type Path, setAt } from './yamledit.ts'

export const VIEW_TYPES = ['table', 'kanban', 'calendar', 'dashboard', 'detail'] as const
export type ViewType = (typeof VIEW_TYPES)[number]
export const DETAIL_SECTIONS = ['fields', 'related', 'history', 'files', 'approvals', 'comments'] as const
export const WIDGET_TYPES = ['metric', 'bar', 'line', 'pie', 'table'] as const

/** defaultTypeConfig 返回切换到该类型时的初始专属配置（与平台的默认视图一致，第 5.11 节）。 */
export function defaultTypeConfig(t: ViewType, obj: ObjectResource | undefined): Record<string, unknown> {
  const fields = fieldsOf(obj)
  const title = obj?.spec?.titleField ?? fields[0]?.name
  switch (t) {
    case 'table':
      return { columns: fields.slice(0, 8).map((f) => f.name) }
    case 'kanban': {
      const g = fields.find((f) => f.type === 'enum')
      return { groupBy: g?.name ?? '', card: title ? [title] : [] }
    }
    case 'calendar': {
      const d = fields.find((f) => f.type === 'date' || f.type === 'datetime')
      const c: Record<string, unknown> = { startField: d?.name ?? '' }
      if (title) c.titleField = title
      return c
    }
    case 'dashboard':
      return { widgets: [] }
    case 'detail':
      return { sections: [{ type: 'fields' }, { type: 'history' }] }
  }
}

/** setViewType 切换类型：删除其他类型的专属配置键，写入新类型的默认配置（已有时保留）。 */
export function setViewType(doc: YamlDoc, t: ViewType, obj: ObjectResource | undefined): void {
  setAt(doc, ['spec', 'type'], t)
  for (const k of VIEW_TYPES) if (k !== t) setAt(doc, ['spec', k], undefined)
  if (!doc.hasIn(['spec', t])) setAt(doc, ['spec', t], defaultTypeConfig(t, obj))
}

export interface Column {
  field: string
  width?: number
}

export function columnsOf(spec: ViewTypes.ViewSpec | undefined): Column[] {
  return (spec?.table?.columns ?? []).map((c) => (typeof c === 'string' ? { field: c } : { ...c }))
}

/** setColumns 写回列：没有列宽的列写成字符串。 */
export function setColumns(doc: YamlDoc, cols: readonly Column[]): void {
  setAt(
    doc,
    ['spec', 'table', 'columns'],
    cols.map((c) => (c.width ? { field: c.field, width: c.width } : c.field)),
  )
}

/** setViewProp 设置 spec 下的键（rel 相对 spec）；undefined、空字符串、空数组删除。 */
export function setViewProp(doc: YamlDoc, rel: Path, value: unknown): void {
  const empty = value === undefined || value === '' || (Array.isArray(value) && value.length === 0)
  setAt(doc, ['spec', ...rel], empty ? undefined : value)
}

export function newView(
  apiVersion: string,
  name: string,
  title: string,
  obj: ObjectResource,
  type: ViewType = 'table',
): ViewResource {
  return {
    apiVersion: apiVersion as ViewResource['apiVersion'],
    kind: 'View',
    metadata: { name, title },
    spec: { object: obj.metadata.name, type, [type]: defaultTypeConfig(type, obj) } as ViewTypes.ViewSpec,
  }
}
