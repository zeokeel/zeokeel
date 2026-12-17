import { describe, expect, it } from 'vitest'
import { formatDate, formatDateTime, formatRelative } from './datetime.ts'

const zh = { locale: 'zh-CN', timeZone: 'Asia/Shanghai' }
const en = { locale: 'en-US', timeZone: 'UTC' }

describe('formatDateTime：绝对时间统一到分钟（日志可带秒）', () => {
  it('按 locale 与时区，24 小时制、两位数', () => {
    expect(formatDateTime('2026-12-01T08:05:09Z', zh)).toBe('2026/12/01 16:05')
    expect(formatDateTime('2026-12-01T08:05:09Z', { ...zh, seconds: true })).toBe('2026/12/01 16:05:09')
    expect(formatDateTime('2026-12-01T08:05:09Z', en)).toBe('12/01/2026, 08:05')
  })
  it('空值显示 "—"（可改），无法解析时原样', () => {
    expect(formatDateTime(undefined, zh)).toBe('—')
    expect(formatDateTime('', zh)).toBe('—')
    expect(formatDateTime(null, { ...zh, empty: '' })).toBe('')
    expect(formatDateTime('not-a-date', zh)).toBe('not-a-date')
  })
  it('接受 Date 与毫秒数', () => {
    expect(formatDateTime(new Date('2026-12-01T08:05:00Z'), zh)).toBe('2026/12/01 16:05')
    expect(formatDateTime(Date.parse('2026-12-01T08:05:00Z'), zh)).toBe('2026/12/01 16:05')
  })
})

describe('formatDate', () => {
  it('只显示日期', () => {
    expect(formatDate('2026-12-01T20:05:00Z', zh)).toBe('2026/12/02')
    expect(formatDate(undefined, zh)).toBe('—')
  })
})

describe('formatRelative：一周内相对时间，更早显示绝对时间', () => {
  const now = Date.parse('2026-12-10T12:00:00Z')
  const at = (ms: number) => new Date(now + ms).toISOString()
  const o = { ...zh, now }
  it('一分钟内为 "现在"', () => {
    expect(formatRelative(at(-20_000), o)).toBe('现在')
  })
  it('分钟、小时、天（过去与将来）', () => {
    expect(formatRelative(at(-5 * 60_000), o)).toBe('5分钟前')
    expect(formatRelative(at(3 * 3600_000), o)).toBe('3小时后')
    expect(formatRelative(at(-3 * 86400_000), o)).toBe('3天前')
    expect(formatRelative(at(-86400_000), o)).toBe('昨天')
  })
  it('超过 7 天显示绝对日期时间', () => {
    expect(formatRelative(at(-10 * 86400_000), o)).toBe('2026/11/30 20:00')
  })
  it('英文', () => {
    expect(formatRelative(at(-2 * 3600_000), { ...en, now })).toBe('2 hours ago')
  })
  it('空值与非法值', () => {
    expect(formatRelative(undefined, o)).toBe('—')
    expect(formatRelative('x', o)).toBe('x')
  })
})
