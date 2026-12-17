// 视图、表单、详情页的派生数据（第 5.10、5.11 节）。
import type { ViewTypes } from '@zeokeel/schema-types'
import type { CalendarEvent } from './calendar.ts'
import type { DetailSection } from './DetailView.tsx'
import { queryArgs } from './data.ts'
import { localDate } from './date.ts'
import type { TransitionInfo, UiManifest } from './manifest.ts'
import { type FieldMeta, fieldsOf, inferLogicalType, listColumns, type ObjectSchema } from './schema.ts'

/** viewColumns：View.table.columns（可带 width）或自动生成的前 8 个字段；不可读字段忽略。 */
export function viewColumns(
  schema: ObjectSchema,
  table?: Partial<ViewTypes.TableView>,
): { columns: FieldMeta[]; widths: Record<string, number> } {
  const widths: Record<string, number> = {}
  if (!table?.columns || table.columns.length === 0) return { columns: listColumns(schema), widths }
  const byName = new Map(fieldsOf(schema).map((f) => [f.name, f]))
  const columns: FieldMeta[] = []
  for (const c of table.columns) {
    const name = typeof c === 'string' ? c : c.field
    const f = byName.get(name)
    if (!f) continue
    columns.push(f)
    if (typeof c !== 'string' && typeof c.width === 'number') widths[name] = c.width
  }
  return { columns, widths }
}

/** formFor：对象在该用途上的 Form 的 UI Schema；没有定义时为 undefined（自动生成）。 */
export function formFor(
  m: UiManifest,
  object: string,
  purpose: 'create' | 'edit' | 'view',
): Record<string, unknown> | undefined {
  for (const f of Object.values(m.forms ?? {})) {
    if (f.spec.object !== object) continue
    const purposes = f.spec.purpose ?? ['create', 'edit']
    if (purposes.includes(purpose) && f.spec.uischema) return f.spec.uischema as unknown as Record<string, unknown>
  }
  return undefined
}

/** detailSections：对象的 detail View；没有时自动生成（全部字段 + 反向关系 + 历史 + 附件 + 审批记录）。 */
export function detailSections(m: UiManifest, object: string): DetailSection[] {
  for (const v of Object.values(m.views ?? {})) {
    if (v.spec.object === object && v.spec.type === 'detail' && v.spec.detail) return [...v.spec.detail.sections]
  }
  const o = m.objects[object]
  if (!o) return []
  const out: DetailSection[] = [{ type: 'fields' }]
  for (const [name, r] of Object.entries(o.relations ?? {})) {
    const s: DetailSection = { type: 'related', relation: name }
    if (r.title) s.title = r.title
    out.push(s)
  }
  if (o.history) out.push({ type: 'history' })
  if (fieldsOf(o.schema).some((f) => f.type === 'file' || f.type === 'multifile')) out.push({ type: 'files' })
  out.push({ type: 'approvals' })
  return out
}

export function needsDialog(t: TransitionInfo): boolean {
  return (t.requiredFields?.length ?? 0) > 0 || Object.keys(t.input?.properties ?? {}).length > 0
}

/** transitionSchema：流转对话框的 Schema（requiredFields + input 的属性 + comment）；commentTitle 为 i18n 的 form.comment。 */
export function transitionSchema(schema: ObjectSchema, t: TransitionInfo, commentTitle = 'comment'): ObjectSchema {
  const props: Record<string, NonNullable<ObjectSchema['properties']>[string]> = {}
  const required: string[] = []
  for (const name of t.requiredFields ?? []) {
    const s = schema.properties?.[name]
    if (!s) continue
    props[name] = s
    required.push(name)
  }
  for (const [name, s] of Object.entries(t.input?.properties ?? {})) props[name] = s
  required.push(...(t.input?.required ?? []))
  props.comment = { type: 'string', title: commentTitle, maxLength: 2000, 'x-zeokeel-type': 'longtext' }
  return { type: 'object', properties: props, required }
}

/** transitionArgs：{id, row_version, ...填写的值}；省略空值。 */
export function transitionArgs(
  record: Record<string, unknown>,
  values: Record<string, unknown>,
): Record<string, unknown> {
  const out: Record<string, unknown> = { id: record.id, row_version: record.row_version }
  for (const [k, v] of Object.entries(values)) if (v !== undefined && v !== null && v !== '') out[k] = v
  return out
}

/** calendarEvents：记录 → 日历事件（日期时间字段按时区取当地日期）。 */
export function calendarEvents(
  rows: ReadonlyArray<Record<string, unknown>>,
  spec: { startField: string; endField?: string; titleField?: string },
  timeZone: string,
  schema?: ObjectSchema,
): CalendarEvent[] {
  const isDt = (name: string, v: unknown) => {
    const s = schema?.properties?.[name]
    return s ? inferLogicalType(s) === 'datetime' : typeof v === 'string' && v.length > 10
  }
  const titleName = spec.titleField ?? 'id'
  const titleMeta = schema ? fieldsOf(schema).find((f) => f.name === titleName) : undefined
  // 标题：枚举取选项标题，引用取展开后的记录标题，其余原样
  const titleOf = (r: Record<string, unknown>): string => {
    const v = r[titleName]
    if (v === undefined || v === null) return String(r.id)
    if (typeof v === 'object' && !Array.isArray(v)) {
      const o = v as { id?: unknown; title?: unknown }
      return typeof o.title === 'string' ? o.title : String(o.id ?? r.id)
    }
    return titleMeta?.options.find((o) => o.value === String(v))?.title ?? String(v)
  }
  const out: CalendarEvent[] = []
  for (const r of rows) {
    const sv = r[spec.startField]
    const start = localDate(sv, isDt(spec.startField, sv), timeZone)
    if (!start) continue
    const ev: CalendarEvent = { id: String(r.id), title: titleOf(r), start }
    if (spec.endField) {
      const evv = r[spec.endField]
      const end = localDate(evv, isDt(spec.endField, evv), timeZone)
      if (end) ev.end = end
    }
    out.push(ev)
  }
  return out
}

/**
 * relatedQuery：详情页关联记录子表的列与 <obj>.query 参数。指回父记录的关联字段不显示（每行都相同）；
 * 其他 ref 列 expand，显示被引用记录的标题而不是 ID（第 7.3 节）。
 */
export function relatedQuery(
  schema: ObjectSchema,
  relField: string,
  parentId: string,
): { columns: FieldMeta[]; args: Record<string, unknown> } {
  const columns = viewColumns(schema).columns.filter((c) => c.name !== relField)
  const fields = columns.map((c) => c.name)
  return {
    columns,
    args: queryArgs({
      fields,
      expand: columns.filter((c) => c.type === 'ref').map((c) => c.name),
      filter: { field: relField, op: 'eq', value: parentId },
      limit: 50,
    }),
  }
}
