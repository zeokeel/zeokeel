import { describe, expect, it } from 'vitest'
import { localDate, localToday } from './date.ts'

describe('localDate（字段值 → 当地日期）', () => {
  it('纯日期字段直接取前 10 位', () => {
    expect(localDate('2026-12-17', false, 'Asia/Shanghai')).toBe('2026-12-17')
    expect(localDate('2026-12-17T23:30:00Z', false, 'Asia/Shanghai')).toBe('2026-12-17')
  })

  it('datetime 字段按 timeZone 取当地日期', () => {
    // 2026-12-17T18:00:00Z：上海已是 18 日凌晨，纽约仍是 17 日
    expect(localDate('2026-12-17T18:00:00Z', true, 'Asia/Shanghai')).toBe('2026-12-18')
    expect(localDate('2026-12-17T18:00:00Z', true, 'America/New_York')).toBe('2026-12-17')
  })

  it('空值与非日期字符串返回 undefined', () => {
    expect(localDate('', true, 'UTC')).toBeUndefined()
    expect(localDate(null, true, 'UTC')).toBeUndefined()
    expect(localDate(123, false, 'UTC')).toBeUndefined()
    expect(localDate('not-a-date', true, 'UTC')).toBeUndefined()
  })
})

describe('localToday（浏览器本地日期）', () => {
  it('输出本地时区的 YYYY-MM-DD（月、日补零）', () => {
    expect(localToday(new Date(2026, 0, 5, 23, 59))).toBe('2026-01-05')
    expect(localToday(new Date(2026, 11, 17, 0, 0))).toBe('2026-12-17')
  })
})
