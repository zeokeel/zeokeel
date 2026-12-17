// 日期时间显示的统一规则（第 12.7 节），控制台、应用站点、移动端共用：
// - 绝对时间：按用户 locale 与时区，年月日两位数 + 24 小时制，精确到分钟（2026/12/01 16:05）；
//   运行日志类（平台任务、流程运行、审计、入站日志）可带秒。
// - 相对时间：只用于动态流（通知、待办、评论、活动）；一周以内显示 "5分钟前"、"3小时后"、"昨天"，
//   更早显示绝对时间；悬停时用 title 给出绝对时间。
// - 空值显示 "—"（调用方可改为空串）；无法解析的值原样显示。
import { getTimeZone } from '@zeokeel/api-client'

export type DateInput = string | number | Date | null | undefined

export interface DateTimeOptions {
  locale: string
  /** IANA 时区；省略时为浏览器时区。 */
  timeZone?: string
  /** 带秒（运行日志）。 */
  seconds?: boolean
  /** 空值显示的文字，默认 "—"。 */
  empty?: string
}

export interface RelativeOptions extends DateTimeOptions {
  /** 当前时间（毫秒，测试用）；默认 Date.now()。 */
  now?: number
}

export const EMPTY_TEXT = '—'

function toDate(v: DateInput): Date | undefined {
  if (v === null || v === undefined || v === '') return undefined
  const d = v instanceof Date ? v : new Date(v)
  return Number.isNaN(d.getTime()) ? undefined : d
}

const cache = new Map<string, Intl.DateTimeFormat>()
function dtf(locale: string, timeZone: string | undefined, opts: Intl.DateTimeFormatOptions): Intl.DateTimeFormat {
  const key = `${locale}|${timeZone ?? ''}|${JSON.stringify(opts)}`
  let f = cache.get(key)
  if (!f) {
    f = new Intl.DateTimeFormat(locale, { ...opts, ...(timeZone ? { timeZone } : {}) })
    cache.set(key, f)
  }
  return f
}

const DATE: Intl.DateTimeFormatOptions = { year: 'numeric', month: '2-digit', day: '2-digit' }

export interface ZonedParts {
  y: number
  m: number
  d: number
  h: number
  min: number
  s: number
}

/** 某时刻在指定时区的年月日时分秒（账期按平台时区自然月计算时使用）。 */
export function zonedParts(at: number, timeZone: string): ZonedParts {
  const parts = dtf('en-US', timeZone, {
    year: 'numeric',
    month: 'numeric',
    day: 'numeric',
    hour: 'numeric',
    minute: 'numeric',
    second: 'numeric',
    hourCycle: 'h23',
  }).formatToParts(new Date(at))
  const get = (t: string) => Number(parts.find((p) => p.type === t)?.value ?? 0)
  return { y: get('year'), m: get('month'), d: get('day'), h: get('hour'), min: get('minute'), s: get('second') }
}

/** 绝对日期时间（到分钟；seconds 时到秒）。 */
export function formatDateTime(v: DateInput, o: DateTimeOptions): string {
  const d = toDate(v)
  if (!d) return v === null || v === undefined || v === '' ? (o.empty ?? EMPTY_TEXT) : String(v)
  return dtf(o.locale, o.timeZone, {
    ...DATE,
    hour: '2-digit',
    minute: '2-digit',
    ...(o.seconds ? { second: '2-digit' } : {}),
    hourCycle: 'h23',
  }).format(d)
}

/** 只显示日期。 */
export function formatDate(v: DateInput, o: DateTimeOptions): string {
  const d = toDate(v)
  if (!d) return v === null || v === undefined || v === '' ? (o.empty ?? EMPTY_TEXT) : String(v)
  return dtf(o.locale, o.timeZone, DATE).format(d)
}

const rtfCache = new Map<string, Intl.RelativeTimeFormat>()

/** 相对时间：一分钟内 "现在"，一周以内按分钟 / 小时 / 天，更早为绝对时间。 */
export function formatRelative(v: DateInput, o: RelativeOptions): string {
  const d = toDate(v)
  if (!d) return v === null || v === undefined || v === '' ? (o.empty ?? EMPTY_TEXT) : String(v)
  let rtf = rtfCache.get(o.locale)
  if (!rtf) {
    rtf = new Intl.RelativeTimeFormat(o.locale, { numeric: 'auto' })
    rtfCache.set(o.locale, rtf)
  }
  const diff = d.getTime() - (o.now ?? Date.now())
  const sec = Math.round(diff / 1000)
  if (Math.abs(sec) < 60) return rtf.format(0, 'second')
  const min = Math.round(sec / 60)
  if (Math.abs(min) < 60) return rtf.format(min, 'minute')
  const h = Math.round(min / 60)
  if (Math.abs(h) < 24) return rtf.format(h, 'hour')
  const day = Math.round(h / 24)
  if (Math.abs(day) < 7) return rtf.format(day, 'day')
  return formatDateTime(d, o)
}

/** 浏览器时区。 */
export function browserTimeZone(): string {
  return getTimeZone()
}
