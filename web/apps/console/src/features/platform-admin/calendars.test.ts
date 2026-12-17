import { describe, expect, it } from 'vitest'
import { formatHours, monthCells, parseHours } from './calendars.ts'

describe('parseHours / formatHours', () => {
  it('解析逗号或分号分隔的时段', () => {
    expect(parseHours('09:00-12:00, 13:00-18:00')).toEqual([
      ['09:00', '12:00'],
      ['13:00', '18:00'],
    ])
    expect(parseHours('9:00-18:00')).toEqual([['09:00', '18:00']])
    expect(parseHours('00:00-24:00')).toEqual([['00:00', '24:00']])
    expect(parseHours('')).toEqual([])
  })
  it('格式错误、结束早于开始或重叠时返回 null', () => {
    expect(parseHours('9-18')).toBeNull()
    expect(parseHours('18:00-09:00')).toBeNull()
    expect(parseHours('09:00-12:00,11:00-13:00')).toBeNull()
    expect(parseHours('25:00-26:00')).toBeNull()
  })
  it('格式化', () => {
    expect(
      formatHours([
        ['09:00', '12:00'],
        ['13:00', '18:00'],
      ]),
    ).toBe('09:00-12:00, 13:00-18:00')
  })
})

describe('monthCells', () => {
  // 2026 年 10 月：1 日为周四
  const cells = monthCells(
    2026,
    10,
    [1, 2, 3, 4, 5],
    [
      { date: '2026-10-01', kind: 'holiday', note: '国庆节' },
      { date: '2026-10-10', kind: 'workday', note: '调休' },
    ],
  )
  it('按周一开头补齐前导空格', () => {
    expect(cells.slice(0, 3).every((c) => c === null)).toBe(true)
    expect(cells[3]).toMatchObject({ date: '2026-10-01', day: 1, kind: 'holiday', note: '国庆节' })
    expect(cells.filter((c) => c !== null)).toHaveLength(31)
  })
  it('区分工作日、休息日、放假与调休上班', () => {
    const at = (d: string) => cells.find((c) => c?.date === d)?.kind
    expect(at('2026-10-02')).toBe('workday')
    expect(at('2026-10-03')).toBe('rest')
    expect(at('2026-10-10')).toBe('adjusted')
  })
})
