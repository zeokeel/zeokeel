import { describe, expect, it } from 'vitest'
import { addDays, daysBetween, roundHalfEven } from './library.ts'

describe('roundHalfEven（同后端 round.go：最短十进制表示上的精确 half-even）', () => {
  it.each([
    [2.5, 0, 2],
    [3.5, 0, 4],
    [-2.5, 0, -2],
    [2.675, 2, 2.68],
    [2.665, 2, 2.66],
    [1.2351, 3, 1.235],
    [1250, -2, 1200],
    [0.125, 2, 0.12],
    [-2.65, 1, -2.6],
    [1e-7, 3, 0],
    [-0.4, 0, 0],
  ])('round(%s, %s) = %s', (x, n, want) => {
    expect(Object.is(roundHalfEven(x, n), want)).toBe(true)
  })

  it('非有限数报错', () => {
    expect(() => roundHalfEven(Number.NaN, 0)).toThrow()
  })
})

describe('daysBetween：应用时区中的日历日之差', () => {
  it('跨午夜即为 1 天，不按 24 小时计', () => {
    expect(daysBetween(new Date('2026-12-10T15:59:00Z'), new Date('2026-12-10T16:01:00Z'), 'Asia/Shanghai')).toBe(1)
    expect(daysBetween(new Date('2026-12-10T15:59:00Z'), new Date('2026-12-10T16:01:00Z'), 'UTC')).toBe(0)
  })
  it('夏令时', () => {
    expect(
      daysBetween(new Date('2026-03-07T12:00:00-05:00'), new Date('2026-03-09T12:00:00-04:00'), 'America/New_York'),
    ).toBe(2)
  })
})

describe('addDays：保持当地钟点', () => {
  it('跨夏令时', () => {
    expect(addDays(new Date('2026-03-07T12:00:00-05:00'), 2, 'America/New_York').toISOString()).toBe(
      '2026-03-09T16:00:00.000Z',
    )
  })
  it('负数与月末', () => {
    expect(addDays(new Date('2027-01-31T00:00:00+08:00'), 1, 'Asia/Shanghai').toISOString()).toBe(
      '2027-01-31T16:00:00.000Z',
    )
    expect(addDays(new Date('2026-12-09T16:00:00Z'), -10, 'Asia/Shanghai').toISOString()).toBe(
      '2026-11-29T16:00:00.000Z',
    )
  })
})

describe('addDays：|n| > 1000000 时求值出错（第 5.15.2 节）', () => {
  const t = new Date('2026-12-09T17:30:00Z')
  it('边界内可求值', () => {
    expect(addDays(t, 1_000_000, 'Asia/Shanghai').getTime()).toBeGreaterThan(t.getTime())
    expect(addDays(t, -1_000_000, 'Asia/Shanghai').getTime()).toBeLessThan(t.getTime())
  })
  it('超出边界抛 RangeError', () => {
    expect(() => addDays(t, 1_000_001, 'Asia/Shanghai')).toThrow(RangeError)
    expect(() => addDays(t, -1_000_001, 'Asia/Shanghai')).toThrow(RangeError)
  })
})
