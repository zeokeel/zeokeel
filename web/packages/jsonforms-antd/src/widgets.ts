// 字段的逻辑类型与默认控件（规格第 5.5.4 节）。
import type { LogicalType } from '@zeokeel/cel'

export type { LogicalType } from '@zeokeel/cel'

/** 字段的 JSON Schema（平台扩展关键字以 x-zeokeel- 开头）。 */
export interface FieldSchema {
  type?: string | readonly string[]
  title?: string
  description?: string
  format?: string
  enum?: readonly unknown[]
  oneOf?: ReadonlyArray<{ const?: unknown; title?: string }>
  items?: FieldSchema
  readOnly?: boolean
  'x-zeokeel-type'?: LogicalType
  'x-zeokeel-ref'?: { object: string; app?: string; match?: Record<string, string> }
  'x-zeokeel-ui'?: {
    widget?: string
    placeholder?: string
    help?: string
    /** widget: location 的参数（ADR-098）。 */
    location?: { maxAccuracy?: number }
    /** widget: camera 的照片水印（ADR-098）。 */
    watermark?: ReadonlyArray<'time' | 'user' | 'location'>
  }
  [key: string]: unknown
}

/** 默认界面控件的标识符（与后端 internal/schema/dsl LogicalTypes 的 Widget 列一致）。 */
export type Widget =
  | 'input'
  | 'textarea'
  | 'richtext'
  | 'number'
  | 'money'
  | 'percent'
  | 'switch'
  | 'date'
  | 'datetime'
  | 'time'
  | 'select'
  | 'multiselect'
  | 'user'
  | 'multiuser'
  | 'department'
  | 'record'
  | 'multirecord'
  | 'upload'
  | 'multiupload'
  | 'email'
  | 'phone'
  | 'url'
  | 'json'
  | 'readonly'
  /** 设备控件（ADR-098）：扫码、定位、拍照；只能经 x-zeokeel-ui.widget 选择。 */
  | 'scan'
  | 'location'
  | 'camera'

export const DEFAULT_WIDGET: Readonly<Record<LogicalType, Widget>> = {
  text: 'input',
  longtext: 'textarea',
  richtext: 'richtext',
  integer: 'number',
  decimal: 'number',
  money: 'money',
  percent: 'percent',
  boolean: 'switch',
  date: 'date',
  datetime: 'datetime',
  time: 'time',
  enum: 'select',
  multienum: 'multiselect',
  user: 'user',
  multiuser: 'multiuser',
  department: 'department',
  ref: 'record',
  multiref: 'multirecord',
  file: 'upload',
  multifile: 'multiupload',
  email: 'email',
  phone: 'phone',
  url: 'url',
  json: 'json',
  autonumber: 'readonly',
}

const WIDGETS = new Set<string>(Object.values(DEFAULT_WIDGET))

/** 设备控件适用的逻辑类型（与后端 internal/schema/dsl/ui_device.go 一致）；不匹配时取默认控件。 */
const DEVICE_WIDGETS: Readonly<Record<string, readonly LogicalType[]>> = {
  scan: ['text'],
  location: ['json'],
  camera: ['file', 'multifile'],
}

/** inferLogicalType 按第 5.5.4 节的推断规则得到逻辑类型；无法推断时返回 undefined。 */
export function inferLogicalType(s: FieldSchema): LogicalType | undefined {
  if (s['x-zeokeel-type']) return s['x-zeokeel-type']
  switch (s.type) {
    case 'string':
      switch (s.format) {
        case 'date':
          return 'date'
        case 'date-time':
          return 'datetime'
        case 'time':
          return 'time'
        case 'email':
          return 'email'
        case 'uri':
          return 'url'
        case 'uuid':
          return s['x-zeokeel-ref'] ? 'ref' : undefined
      }
      if (s.oneOf || s.enum) return 'enum'
      return 'text'
    case 'integer':
      return 'integer'
    case 'number':
      return 'decimal'
    case 'boolean':
      return 'boolean'
    case 'object':
      return 'json'
    default:
      return undefined
  }
}

/** widgetOf 返回字段的界面控件：x-zeokeel-ui.widget 优先，否则为逻辑类型的默认控件。 */
export function widgetOf(s: FieldSchema): Widget | undefined {
  const w = s['x-zeokeel-ui']?.widget
  if (w && WIDGETS.has(w)) return w as Widget
  const t = inferLogicalType(s)
  // ref 字段的扫码在桌面端退化为记录选择（移动端另行处理，见 apps/mobile 的 controlKind）
  if (w && t && DEVICE_WIDGETS[w]?.includes(t)) return w as Widget
  return t ? DEFAULT_WIDGET[t] : undefined
}
