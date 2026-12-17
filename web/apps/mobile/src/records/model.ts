// 移动端记录详情（第 12.6 节；区块同第 5.11 节 detail 视图）。
import {
  availableTransitions,
  capabilityId,
  type DetailSection,
  detailFields,
  detailSections,
  type FieldMeta,
  type FormatOptions,
  fieldsOf,
  formatValue,
  type NamedAction,
  type ObjectSchema,
  objectActions,
  type TransitionInfo,
  type UiManifest,
} from '@zeokeel/renderer'

/**
 * mobileSections：详情区块（detail View 或自动生成，与桌面端相同）；视图未声明评论区块时追加在末尾（ADR-117）。
 * 各区块是否显示由页面按能力判定（历史、审批、评论）。
 */
export function mobileSections(m: UiManifest, object: string): DetailSection[] {
  const out = detailSections(m, object)
  return out.some((s) => s.type === 'comments') ? out : [...out, { type: 'comments' }]
}

/** sectionFields：字段区显示的字段（区块指定 fields 时只取这些）。 */
export function sectionFields(schema: ObjectSchema, s: DetailSection): FieldMeta[] {
  const all = detailFields(schema)
  return s.fields ? all.filter((f) => s.fields?.includes(f.name)) : all
}

/** recordTransitions：按记录当前状态与当前用户可调用的流转能力列出可执行的流转（第 12.3.2 节）。 */
export function recordTransitions(
  app: string,
  object: string,
  m: UiManifest,
  record: Record<string, unknown>,
  caps: ReadonlySet<string> | undefined,
): TransitionInfo[] {
  const sm = m.objects[object]?.stateMachine
  if (!sm || !caps) return []
  const state = record[sm.field]
  const available = new Set(sm.transitions.map((t) => t.name).filter((n) => caps.has(capabilityId(app, object, n))))
  return availableTransitions(sm, typeof state === 'string' ? state : undefined, available)
}

/** recordActions：详情页可执行的自定义动作（ADR-050）：本对象的动作，详情视图给出 actions 时按其限定。 */
export function recordActions(m: UiManifest, object: string): NamedAction[] {
  const dv = Object.values(m.views ?? {}).find((v) => v.spec.object === object && v.spec.type === 'detail')
  return objectActions(m, object, dv)
}

/** 操作面板的一项；danger 为危险操作（删除）。 */
export interface SheetItem {
  key: string
  text: string
  danger?: boolean
}

/** sheetItems：操作面板的项，流转在前、动作其次、记录操作（更换负责人、打印、删除，键 op:<名>）在后。 */
export function sheetItems(
  transitions: readonly TransitionInfo[],
  actions: readonly NamedAction[],
  ops: readonly SheetItem[] = [],
): SheetItem[] {
  return [
    ...transitions.map((t) => ({ key: `transition:${t.name}`, text: t.title ?? t.name })),
    ...actions.map((a) => ({ key: `action:${a.name}`, text: a.title })),
    ...ops,
  ]
}

/**
 * footerLayout：详情底栏的主次（ADR-145）。可编辑时 "编辑" 是主按钮；否则第一个可用的状态流转是主按钮
 * （动作与记录操作不抢主位）。其余项进次要按钮（一项时显示该项名称，多项时为 "更多操作"）打开的面板。
 */
export function footerLayout<T extends SheetItem & { disabled?: boolean }>(
  canEdit: boolean,
  items: readonly T[],
): { primary: 'edit' | T | undefined; rest: T[] } {
  if (canEdit) return { primary: 'edit', rest: [...items] }
  const primary = items.find((x) => x.key.startsWith('transition:') && !x.disabled)
  return { primary, rest: items.filter((x) => x !== primary) }
}

/**
 * relatedLine：关联记录列表的一行——标题（titleField 的显示值，引用字段显示被引用记录的标题）与摘要
 * （其余非空列的 "字段 值"，至多 2 项；不含指回父记录的列）。都没有时才显示记录 ID。
 */
export function relatedLine(
  m: UiManifest,
  object: string,
  relField: string,
  row: Record<string, unknown>,
  fmt: FormatOptions,
): { title: string; description?: string } {
  const fields = fieldsOf(m.objects[object]?.schema ?? { type: 'object', properties: {} }).filter(
    (f) => f.name !== relField,
  )
  const text = (f: FieldMeta) => {
    const v = row[f.name]
    if (v === null || v === undefined || v === '') return ''
    return formatValue(f, v, fmt)
  }
  const tf = m.objects[object]?.titleField
  const titleMeta = fields.find((f) => f.name === tf)
  let title = titleMeta ? text(titleMeta) : ''
  let used = titleMeta?.name
  if (!title) {
    const first = fields.find((f) => (f.type === 'text' || f.type === 'autonumber') && text(f) !== '')
    if (first) {
      title = text(first)
      used = first.name
    }
  }
  const rest = fields
    .filter((f) => f.name !== used)
    .map((f) => [f.title, text(f)] as const)
    .filter(([, v]) => v !== '')
    .slice(0, 2)
    .map(([k, v]) => `${k} ${v}`)
  return { title: title || String(row.id ?? ''), ...(rest.length ? { description: rest.join(' · ') } : {}) }
}

/** conversionLabelField：转换弹层中明细的显示字段：明细对象的标题字段，否则第一个文本字段（与桌面端对话框相同）。 */
export function conversionLabelField(m: UiManifest, a: NamedAction): FieldMeta | undefined {
  const childName = m.objects[a.object ?? '']?.compositions?.find((c) => c.name === a.lines?.from)?.object
  const child = childName ? m.objects[childName] : undefined
  if (!child) return undefined
  const fs = fieldsOf(child.schema)
  return fs.find((f) => f.name === child.titleField) ?? fs.find((f) => f.type === 'text') ?? fs[0]
}
