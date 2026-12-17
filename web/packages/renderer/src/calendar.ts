// 日历视图的日期计算（月 / 周 / 日，第 12.3.2 节）。日期为 YYYY-MM-DD，按日历日计算，与时区无关。

export type CalendarMode = 'month' | 'week' | 'day'

export interface CalendarEvent {
  id: string
  title: string
  /** YYYY-MM-DD（datetime 字段取当地日期）。 */
  start: string
  end?: string
}

const parse = (s: string): Date => {
  const [y = 0, m = 1, d = 1] = s.split('-').map(Number)
  return new Date(Date.UTC(y, m - 1, d))
}
const fmt = (d: Date): string => d.toISOString().slice(0, 10)
const addDays = (s: string, n: number): string => {
  const d = parse(s)
  d.setUTCDate(d.getUTCDate() + n)
  return fmt(d)
}
/** 周一为一周的第一天。 */
const mondayOf = (s: string): string => addDays(s, -((parse(s).getUTCDay() + 6) % 7))

/** monthGrid：月视图的 42 个格子（6 周，从包含 1 日的那周的周一开始）。 */
export function monthGrid(anchor: string): string[] {
  const first = `${anchor.slice(0, 7)}-01`
  const start = mondayOf(first)
  return Array.from({ length: 42 }, (_, i) => addDays(start, i))
}

export function weekDays(anchor: string): string[] {
  const start = mondayOf(anchor)
  return Array.from({ length: 7 }, (_, i) => addDays(start, i))
}

/** rangeOf：当前视图需要查询的日期闭区间。 */
export function rangeOf(mode: CalendarMode, anchor: string): [string, string] {
  if (mode === 'day') return [anchor, anchor]
  const days = mode === 'week' ? weekDays(anchor) : monthGrid(anchor)
  return [days[0] ?? anchor, days[days.length - 1] ?? anchor]
}

/** 时区 timeZone 在时刻 ms 的 UTC 偏移（毫秒，东为正）。 */
function offsetAt(ms: number, timeZone: string): number {
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone,
    hourCycle: 'h23',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  }).formatToParts(new Date(ms))
  const n = (t: string) => Number(parts.find((p) => p.type === t)?.value)
  const local = Date.UTC(n('year'), n('month') - 1, n('day'), n('hour'), n('minute'), n('second'))
  return local - Math.floor(ms / 1000) * 1000
}

/** 时区 timeZone 中 day（YYYY-MM-DD）00:00 对应的时刻（毫秒）。 */
export function startOfDay(day: string, timeZone: string): number {
  const guess = parse(day).getTime()
  const first = guess - offsetAt(guess, timeZone)
  return guess - offsetAt(first, timeZone)
}

/**
 * queryRange：日历查询的 between 区间。起始字段是 date 时为显示范围的首末日期；是 datetime 时为首日 00:00 至末日
 * 24:00 前的 RFC 3339 时刻（应用时区），datetime 字段不接受日期值。
 */
export function queryRange(mode: CalendarMode, anchor: string, datetime: boolean, timeZone: string): [string, string] {
  const [from, to] = rangeOf(mode, anchor)
  if (!datetime) return [from, to]
  const start = startOfDay(from, timeZone)
  const end = startOfDay(addDays(to, 1), timeZone) - 1
  return [new Date(start).toISOString(), new Date(end).toISOString()]
}

/** shiftAnchor：前后翻一页。 */
export function shiftAnchor(mode: CalendarMode, anchor: string, n: number): string {
  if (mode === 'day') return addDays(anchor, n)
  if (mode === 'week') return addDays(anchor, 7 * n)
  const d = parse(anchor)
  const day = d.getUTCDate()
  const t = new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + n, 1))
  const last = new Date(Date.UTC(t.getUTCFullYear(), t.getUTCMonth() + 1, 0)).getUTCDate()
  t.setUTCDate(Math.min(day, last))
  return fmt(t)
}

/** eventsOn：某一天的事件（含跨天事件）。 */
export function eventsOn(events: readonly CalendarEvent[], day: string): CalendarEvent[] {
  return events.filter((e) => e.start <= day && (e.end ?? e.start) >= day)
}
