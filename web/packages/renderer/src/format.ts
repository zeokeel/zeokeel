// 字段值的只读显示（规格第 12.7 节：按用户 locale 与时区格式化）。返回纯文本，由 React 转义。
import { formatDateTime, isDecimalString } from '@zeokeel/ui'
import type { FieldMeta } from './schema.ts'

export interface FormatOptions {
  locale: string
  timeZone: string
  yes: string
  no: string
}

const CURRENCY = /^[A-Z]{3}$/

/** 金额的缺省币种（ADR-128）：人民币。 */
export const DEFAULT_CURRENCY = 'CNY'

/** 金额字段的币种：x-zeokeel-ui.currency（ISO 4217 三位大写代码），缺省人民币。 */
export function currencyOf(f: Pick<FieldMeta, 'schema'>): string {
  const ui = f.schema['x-zeokeel-ui']
  const c = ui && typeof ui === 'object' ? (ui as { currency?: unknown }).currency : undefined
  return typeof c === 'string' && CURRENCY.test(c) ? c : DEFAULT_CURRENCY
}

function formatDecimal(v: string, locale: string, scale: number | undefined, currency?: string): string {
  if (!isDecimalString(v)) return v
  const frac = v.split('.')[1]?.length ?? 0
  const digits = scale ?? frac
  // Intl.NumberFormat 接受十进制字符串并按原文精确格式化（不经过 float64）；金额带币种符号（窄符号：¥、$）
  const nf = new Intl.NumberFormat(locale, {
    ...(currency ? { style: 'currency', currency, currencyDisplay: 'narrowSymbol' } : {}),
    minimumFractionDigits: digits,
    maximumFractionDigits: Math.max(digits, frac),
  })
  return nf.format(v as `${number}`)
}

/** 金额显示（带币种符号，按字段精度；缺省两位小数）：表格、详情、指标卡共用。 */
export function formatMoney(v: string | number, o: { locale: string; currency?: string; scale?: number }): string {
  return formatDecimal(String(v), o.locale, o.scale, o.currency ?? DEFAULT_CURRENCY)
}

function stripHtml(html: string): string {
  const lower = html.toLowerCase()
  let out = ''
  let i = 0
  while (i < html.length) {
    const lt = html.indexOf('<', i)
    if (lt < 0) {
      out += html.slice(i)
      break
    }
    out += html.slice(i, lt)
    if (html.startsWith('<!--', lt)) {
      const end = html.indexOf('-->', lt + 4)
      i = end < 0 ? html.length : end + 3
      continue
    }
    let p = lt + 1
    if (html.charAt(p) === '/') p++
    if (!isAsciiLetter(html.charCodeAt(p))) {
      out += '<'
      i = lt + 1
      continue
    }
    const nameStart = p
    while (p < html.length && isTagNameChar(html.charCodeAt(p))) p++
    const name = lower.slice(nameStart, p)
    let q = p
    let quote = ''
    while (q < html.length) {
      const c = html.charAt(q)
      if (quote) {
        if (c === quote) quote = ''
      } else if (c === '"' || c === "'") {
        quote = c
      } else if (c === '>') {
        break
      }
      q++
    }
    if (q >= html.length) {
      out += html.slice(lt)
      break
    }
    i = q + 1
    if (name === 'script' || name === 'style') i = skipElement(lower, i, name)
  }
  return out
    .replace(/&nbsp;/g, ' ')
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'")
    .replace(/&amp;/g, '&')
}

function isAsciiLetter(code: number): boolean {
  return (code >= 65 && code <= 90) || (code >= 97 && code <= 122)
}

function isTagNameChar(code: number): boolean {
  return isAsciiLetter(code) || (code >= 48 && code <= 57)
}

function skipElement(lower: string, from: number, name: string): number {
  let pos = from
  const close = `</${name}`
  while (pos < lower.length) {
    const idx = lower.indexOf(close, pos)
    if (idx < 0) return lower.length
    let k = idx + close.length
    while (k < lower.length && /\s/.test(lower.charAt(k))) k++
    if (lower.charAt(k) === '>') return k + 1
    pos = idx + 2
  }
  return lower.length
}

function titleOf(f: FieldMeta, v: unknown): string {
  const s = String(v)
  return f.options.find((o) => o.value === s)?.title ?? s
}

export function formatValue(f: FieldMeta, v: unknown, o: FormatOptions): string {
  if (v === null || v === undefined) return ''
  switch (f.type) {
    case 'enum':
      return titleOf(f, v)
    case 'multienum':
      return Array.isArray(v) ? v.map((x) => titleOf(f, x)).join('、') : String(v)
    case 'boolean':
      return v === true ? o.yes : v === false ? o.no : String(v)
    case 'money':
    case 'decimal': {
      const scale = typeof f.schema['x-zeokeel-scale'] === 'number' ? f.schema['x-zeokeel-scale'] : undefined
      const currency = f.type === 'money' ? currencyOf(f) : undefined
      return typeof v === 'string' || typeof v === 'number'
        ? formatDecimal(String(v), o.locale, scale ?? (currency ? 2 : undefined), currency)
        : String(v)
    }
    case 'integer':
      return typeof v === 'number' ? new Intl.NumberFormat(o.locale).format(v) : String(v)
    case 'percent':
      return typeof v === 'number'
        ? new Intl.NumberFormat(o.locale, { style: 'percent', maximumFractionDigits: 4 }).format(v)
        : String(v)
    case 'datetime':
      // 字段值带秒；统一格式见 @zeokeel/ui 的 datetime.ts
      return typeof v === 'string'
        ? formatDateTime(v, { locale: o.locale, timeZone: o.timeZone, seconds: true, empty: '' })
        : String(v)
    case 'ref':
    case 'user':
    case 'department':
      if (typeof v === 'object' && !Array.isArray(v)) {
        const r = v as { id?: unknown; title?: unknown }
        return typeof r.title === 'string' ? r.title : String(r.id ?? '')
      }
      return String(v)
    case 'richtext':
      return typeof v === 'string' ? stripHtml(v) : String(v)
    case 'json':
      return JSON.stringify(v)
    default:
      if (Array.isArray(v)) return v.map((x) => (typeof x === 'object' ? JSON.stringify(x) : String(x))).join('、')
      if (typeof v === 'object') return JSON.stringify(v)
      return String(v)
  }
}

/** formatAt：时间戳（RFC 3339）按用户 locale 与时区显示到分钟（历史、通知等 "何时" 的统一格式）；无法解析时原样。 */
export function formatAt(v: string | null | undefined, o: Pick<FormatOptions, 'locale' | 'timeZone'>): string {
  return formatDateTime(v, { locale: o.locale, timeZone: o.timeZone, empty: '' })
}
