import { describe, expect, it } from 'vitest'
import { type CalendarEvent, eventsOn, monthGrid, queryRange, rangeOf, shiftAnchor, weekDays } from './calendar.ts'

describe('日历网格（View(calendar)：月 / 周 / 日，第 12.3.2 节）', () => {
  it('monthGrid 从周一开始，覆盖整月，6 行 × 7 列', () => {
    const g = monthGrid('2026-12-10')
    expect(g).toHaveLength(42)
    expect(g[0]).toBe('2026-11-30')
    expect(g).toContain('2026-12-01')
    expect(g).toContain('2026-12-31')
  })

  it('weekDays 返回所在周的周一到周日', () => {
    expect(weekDays('2026-12-10')).toEqual([
      '2026-12-07',
      '2026-12-08',
      '2026-12-09',
      '2026-12-10',
      '2026-12-11',
      '2026-12-12',
      '2026-12-13',
    ])
  })

  it('rangeOf 给出查询区间（闭区间，日期）', () => {
    expect(rangeOf('month', '2026-12-10')).toEqual(['2026-11-30', '2027-01-10'])
    expect(rangeOf('week', '2026-12-10')).toEqual(['2026-12-07', '2026-12-13'])
    expect(rangeOf('day', '2026-12-10')).toEqual(['2026-12-10', '2026-12-10'])
  })

  it('shiftAnchor 前后翻页', () => {
    expect(shiftAnchor('month', '2026-12-10', 1)).toBe('2027-01-10')
    expect(shiftAnchor('week', '2026-12-10', -1)).toBe('2026-12-03')
    expect(shiftAnchor('day', '2026-12-31', 1)).toBe('2027-01-01')
  })

  it('eventsOn：跨天事件在每一天都出现', () => {
    const ev: CalendarEvent[] = [
      { id: 'a', title: 'A', start: '2026-12-09', end: '2026-12-11' },
      { id: 'b', title: 'B', start: '2026-12-10' },
    ]
    expect(eventsOn(ev, '2026-12-10').map((e) => e.id)).toEqual(['a', 'b'])
    expect(eventsOn(ev, '2026-12-11').map((e) => e.id)).toEqual(['a'])
    expect(eventsOn(ev, '2026-12-12')).toEqual([])
  })
})

describe('queryRange（日历查询区间：datetime 起始字段按应用时区换算为 RFC 3339 时刻）', () => {
  it('date 字段直接用显示范围的首末日期', () => {
    expect(queryRange('day', '2026-12-11', false, 'Asia/Shanghai')).toEqual(['2026-12-11', '2026-12-11'])
  })
  it('datetime 字段：首日 00:00 至末日 24:00 前（应用时区）', () => {
    expect(queryRange('day', '2026-12-11', true, 'Asia/Shanghai')).toEqual([
      '2026-12-10T16:00:00.000Z',
      '2026-12-11T15:59:59.999Z',
    ])
    expect(queryRange('month', '2026-12-11', true, 'UTC')).toEqual([
      '2026-11-30T00:00:00.000Z',
      '2027-01-10T23:59:59.999Z',
    ])
  })
  it('夏令时切换日按当天的偏移计算', () => {
    // 纽约 2026-03-08 02:00 进入夏令时（UTC−5 → UTC−4）
    expect(queryRange('day', '2026-03-08', true, 'America/New_York')).toEqual([
      '2026-03-08T05:00:00.000Z',
      '2026-03-09T03:59:59.999Z',
    ])
  })
})
