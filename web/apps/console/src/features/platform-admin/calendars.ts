import type { CalendarDay, WorkSpan } from '@zeokeel/api-client'

// 工作日历页面的纯函数（ADR-090）：时段文本的解析与格式化、月历格子。

const CLOCK = /^(\d{1,2}):(\d{2})$/

function minutes(s: string): number | null {
  const m = CLOCK.exec(s.trim())
  if (!m) return null
  const h = Number(m[1])
  const mi = Number(m[2])
  if (mi > 59 || h > 24 || (h === 24 && mi !== 0)) return null
  return h * 60 + mi
}

const pad = (n: number) => String(n).padStart(2, '0')

/** 解析 "09:00-12:00, 13:00-18:00"（逗号、分号或换行分隔）；格式错误、结束不晚于开始或时段重叠时返回 null。 */
export function parseHours(text: string): WorkSpan[] | null {
  const parts = text
    .split(/[,;，；\n]/)
    .map((s) => s.trim())
    .filter(Boolean)
  const out: WorkSpan[] = []
  let last = -1
  for (const p of parts) {
    const [a, b, extra] = p.split(/[-–~]/)
    if (a === undefined || b === undefined || extra !== undefined) return null
    const s = minutes(a)
    const e = minutes(b)
    if (s === null || e === null || e <= s || s < last) return null
    last = e
    out.push([`${pad(Math.floor(s / 60))}:${pad(s % 60)}`, `${pad(Math.floor(e / 60))}:${pad(e % 60)}`])
  }
  return out
}

export function formatHours(spans: readonly WorkSpan[]): string {
  return spans.map(([a, b]) => `${a}-${b}`).join(', ')
}

export type DayKindView = 'workday' | 'rest' | 'holiday' | 'adjusted'

export interface MonthCell {
  date: string
  day: number
  kind: DayKindView
  note?: string
}

/** 月历格子（周一开头，前导为 null）：按工作日规则与特殊日期标记每一天。 */
export function monthCells(
  year: number,
  month: number,
  weekdays: readonly number[],
  days: readonly CalendarDay[],
): (MonthCell | null)[] {
  const special = new Map(days.map((d) => [d.date, d]))
  const first = new Date(Date.UTC(year, month - 1, 1))
  const lead = (first.getUTCDay() + 6) % 7 // 周一为 0
  const count = new Date(Date.UTC(year, month, 0)).getUTCDate()
  const out: (MonthCell | null)[] = Array.from({ length: lead }, () => null)
  for (let d = 1; d <= count; d++) {
    const date = `${year}-${pad(month)}-${pad(d)}`
    const iso = ((lead + d - 1) % 7) + 1 // 1 = 周一
    const sp = special.get(date)
    let kind: DayKindView = weekdays.includes(iso) ? 'workday' : 'rest'
    if (sp?.kind === 'holiday') kind = 'holiday'
    else if (sp?.kind === 'workday') kind = 'adjusted'
    out.push({ date, day: d, kind, ...(sp?.note ? { note: sp.note } : {}) })
  }
  return out
}
