// 移动端表单渲染器（规格第 12.6 节）：与桌面端使用同一份 JSON Schema / UI Schema（第 12.3.3 节），
// 只把控件换成 antd-mobile。UI Schema 先经 @zeokeel/renderer 的 prepareUiSchema 预处理（x-zeokeel-cel → 函数条件），
// 规则仍由 @jsonforms/core 求值，语义与桌面端一致。

import { isEnabled, isReadonly, isVisible, type UISchemaElement } from '@jsonforms/core'
import { type Ajv, schemaErrors, type FieldSchema as WidgetSchema, widgetOf } from '@zeokeel/jsonforms-antd'
import type { FieldSchema, ObjectSchema } from '@zeokeel/renderer'
import { type CascadeRef, normalizeDecimal } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'

/** 移动端控件种类（第 5.5.4 节默认控件的移动端子集）。 */
export type ControlKind =
  | 'input'
  | 'textarea'
  | 'integer'
  | 'decimal'
  | 'percent'
  | 'switch'
  | 'date'
  | 'datetime'
  | 'time'
  | 'select'
  | 'multiselect'
  | 'picker'
  | 'file'
  | 'json'
  | 'readonly'
  /** 移动端不提供编辑的控件（富文本）：只读显示并提示到桌面端编辑。 */
  | 'unsupported'
  /** 组成明细（ADR-060）：明细卡片列表，点击卡片在弹层中编辑一行。 */
  | 'subtable'
  /** 设备控件（ADR-098）：扫码（文本、关联）、定位（json）、拍照（附件）。 */
  | 'scan'
  | 'location'
  | 'camera'

/** controlKind：x-zeokeel-ui.widget 优先，否则按逻辑类型的默认控件（与桌面端 widgetOf 相同）。 */
export function controlKind(s: FieldSchema): ControlKind {
  if (s.type === 'array' && s['x-zeokeel-composition'] !== undefined) return 'subtable'
  // 关联字段的扫码在桌面端退化为记录选择，移动端按扫到的业务编号匹配记录
  const w = (s['x-zeokeel-ui'] as { widget?: string } | undefined)?.widget
  if (w === 'scan' && s['x-zeokeel-ref'] !== undefined && s.type === 'string') return 'scan'
  switch (widgetOf(s as WidgetSchema)) {
    case 'scan':
      return 'scan'
    case 'location':
      return 'location'
    case 'camera':
      return 'camera'
    case 'input':
    case 'email':
    case 'phone':
    case 'url':
      return 'input'
    case 'textarea':
      return 'textarea'
    case 'number':
      return s.type === 'integer' ? 'integer' : 'decimal'
    case 'money':
      return 'decimal'
    case 'percent':
      return 'percent'
    case 'switch':
      return 'switch'
    case 'date':
      return 'date'
    case 'datetime':
      return 'datetime'
    case 'time':
      return 'time'
    case 'select':
      return 'select'
    case 'multiselect':
      return 'multiselect'
    case 'user':
    case 'multiuser':
    case 'department':
    case 'record':
    case 'multirecord':
      return 'picker'
    case 'upload':
    case 'multiupload':
      return 'file'
    case 'json':
      return 'json'
    case 'readonly':
      return 'readonly'
    case 'richtext':
      return 'unsupported'
    default:
      return 'input'
  }
}

export type LayoutNode =
  | { kind: 'control'; name: string; label: string; required: boolean; readOnly: boolean; control: ControlKind }
  | { kind: 'group'; label: string; children: LayoutNode[] }
  | { kind: 'tabs'; tabs: Array<{ label: string; children: LayoutNode[] }> }
  | { kind: 'label'; text: string }

type Json = Record<string, unknown>
const isObj = (v: unknown): v is Json => v !== null && typeof v === 'object' && !Array.isArray(v)

function fieldOfScope(scope: unknown): string | undefined {
  if (typeof scope !== 'string') return undefined
  return /^#\/properties\/([^/]+)$/.exec(scope)?.[1]
}

/**
 * layoutTree：按当前数据求值规则后的布局树。HIDE / SHOW 不满足的元素不出现；DISABLE、READONLY 作用于元素及其子元素
 * （以只读显示）。HorizontalLayout 在窄屏上纵向排列；Categorization 为页签。未知元素忽略。
 */
export function layoutTree(uischema: unknown, schema: ObjectSchema, data: Json, ajv: Ajv): LayoutNode[] {
  const required = new Set(schema.required ?? [])
  const walk = (el: unknown, parentRO: boolean): LayoutNode[] => {
    if (!isObj(el) || typeof el.type !== 'string') return []
    const ui = el as unknown as UISchemaElement
    if (!isVisible(ui, data, '', ajv, undefined)) return []
    const ro = parentRO || !isEnabled(ui, data, '', ajv, undefined) || isReadonly(ui, data, '', ajv, undefined)
    const kids = (): LayoutNode[] => (Array.isArray(el.elements) ? el.elements.flatMap((x) => walk(x, ro)) : [])
    const label = typeof el.label === 'string' ? el.label : ''
    switch (el.type) {
      case 'VerticalLayout':
      case 'HorizontalLayout':
        return kids()
      case 'Group':
        return [{ kind: 'group', label, children: kids() }]
      case 'Categorization': {
        const tabs = (Array.isArray(el.elements) ? el.elements : [])
          .filter((c): c is Json => isObj(c) && c.type === 'Category')
          .filter((c) => isVisible(c as unknown as UISchemaElement, data, '', ajv, undefined))
          .map((c) => ({
            label: typeof c.label === 'string' ? c.label : '',
            children: Array.isArray(c.elements) ? c.elements.flatMap((x) => walk(x, ro)) : [],
          }))
        return tabs.length ? [{ kind: 'tabs', tabs }] : []
      }
      case 'Label':
        return typeof el.text === 'string' ? [{ kind: 'label', text: el.text }] : []
      case 'Control': {
        const name = fieldOfScope(el.scope)
        const fs = name ? schema.properties?.[name] : undefined
        if (!name || !fs) return []
        const control = controlKind(fs)
        return [
          {
            kind: 'control',
            name,
            label: label || fs.title || name,
            required: required.has(name),
            readOnly: ro || fs.readOnly === true || control === 'readonly',
            control,
          },
        ]
      }
      default:
        return []
    }
  }
  return walk(uischema, false)
}

/**
 * validate：JSON Schema 校验（ajv 2020 + 平台格式，与桌面端同一个 createAjv 与 schemaErrors）：按提交的样子校验，
 * 空值等同未填，schema 外的键（id、row_version）不参与。
 */
export function validate(ajv: Ajv, schema: ObjectSchema, data: Json): ErrorObject[] {
  return schemaErrors(ajv, schema as Record<string, unknown>, data)
}

/** controlNames：布局节点（含分组、页签）中的字段名，按出现顺序。 */
export function controlNames(nodes: readonly LayoutNode[]): string[] {
  return nodes.flatMap((n) => {
    switch (n.kind) {
      case 'control':
        return [n.name]
      case 'group':
        return controlNames(n.children)
      case 'tabs':
        return n.tabs.flatMap((t) => controlNames(t.children))
      default:
        return []
    }
  })
}

/** errorsByField：错误按字段分组；required 错误归到缺失的字段，对象级错误归到 ""。 */
export function errorsByField(errors: readonly ErrorObject[]): Record<string, string[]> {
  const out: Record<string, string[]> = {}
  for (const e of errors) {
    // 明细中的错误（/lines/2、/lines/2/qty）归到明细字段本身
    const top = e.instancePath.split('/')[1]
    const missing = e.keyword === 'required' ? (e.params as { missingProperty?: string }).missingProperty : undefined
    const field = top || missing || ''
    out[field] ??= []
    out[field].push(e.message ?? '')
  }
  return out
}

/** decimal / money：输入文本 → 十进制字符串（第 5.5.4 节）；不合法的原样交给校验报错。 */
export function fromDecimalInput(text: string): string | undefined {
  const t = text.trim()
  if (t === '') return undefined
  return normalizeDecimal(t) ?? t
}

const clean = (x: number) => Number(x.toPrecision(12))

/** percent 字段（0–1）→ 输入框的百分数文本。 */
export function toPercentText(v: unknown): string {
  return typeof v === 'number' && Number.isFinite(v) ? String(clean(v * 100)) : ''
}

export function fromPercentText(text: string): number | undefined {
  if (text.trim() === '') return undefined
  const n = Number(text)
  return Number.isFinite(n) ? clean(n / 100) : undefined
}

const DATE = /^(\d{4})-(\d{2})-(\d{2})$/
const pad = (n: number) => String(n).padStart(2, '0')

/** 字段值 → 日期选择器的 Date（date 按本地日历日）。 */
export function dateFromValue(kind: 'date' | 'datetime', v: unknown): Date | undefined {
  if (typeof v !== 'string' || v === '') return undefined
  if (kind === 'date') {
    const m = DATE.exec(v)
    return m ? new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3])) : undefined
  }
  const d = new Date(v)
  return Number.isNaN(d.getTime()) ? undefined : d
}

/** 日期选择器的 Date → 字段值：date 为 YYYY-MM-DD，datetime 为 RFC 3339（UTC）。 */
export function dateToValue(kind: 'date' | 'datetime', d: Date): string {
  if (kind === 'datetime') return d.toISOString()
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

const TIME = /^(\d{2}):(\d{2}):(\d{2})$/

/** time 字段（HH:MM:SS）→ 时、分、秒三列的值。 */
export function timeFromValue(v: unknown): [string, string, string] {
  const m = typeof v === 'string' ? TIME.exec(v) : null
  return m ? [m[1] ?? '00', m[2] ?? '00', m[3] ?? '00'] : ['00', '00', '00']
}

export function timeToValue(cols: readonly (string | number | null | undefined)[]): string {
  return cols
    .slice(0, 3)
    .map((c) => pad(Number(c ?? 0)))
    .join(':')
}

export type EntityKind = 'user' | 'department' | 'record'

/** pickerTarget：选择器控件的对象种类、是否多选、记录选择的目标对象（x-zeokeel-ref）。其他控件为 undefined。 */
export function pickerTarget(s: FieldSchema): { kind: EntityKind; multiple: boolean; target?: CascadeRef } | undefined {
  const w = widgetOf(s as WidgetSchema)
  const multiple = s.type === 'array'
  switch (w) {
    case 'user':
    case 'multiuser':
      return { kind: 'user', multiple }
    case 'department':
      return { kind: 'department', multiple }
    case 'record':
    case 'multirecord': {
      const ref = s['x-zeokeel-ref'] ?? s.items?.['x-zeokeel-ref']
      return ref ? { kind: 'record', multiple, target: ref } : { kind: 'record', multiple }
    }
    default:
      return undefined
  }
}

/** idsOf：选择器 / 附件字段的值（单个 ID 或 ID 数组）→ ID 列表。 */
export function idsOf(v: unknown): string[] {
  if (Array.isArray(v)) return v.filter((x): x is string => typeof x === 'string')
  return typeof v === 'string' && v !== '' ? [v] : []
}

/**
 * fieldWriter 返回按字段写回表单数据的函数：总是基于 latest.current（最新数据）合并，并立即更新它。
 * 附件上传、选择器等异步控件完成时调用的是早先渲染的回调，不能用回调闭包里的旧 data 覆盖其他字段。
 */
export function fieldWriter(
  latest: { current: Record<string, unknown> },
  onChange: (data: Record<string, unknown>) => void,
): (name: string, v: unknown) => void {
  return (name, v) => {
    const next = { ...latest.current }
    if (v === undefined) delete next[name]
    else next[name] = v
    latest.current = next
    onChange(next)
  }
}
