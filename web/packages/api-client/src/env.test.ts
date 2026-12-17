import { afterEach, describe, expect, it, vi } from 'vitest'
import { getTimeZone, prefersReducedMotion } from './env.ts'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('getTimeZone', () => {
  it('返回运行时区（与 Intl 一致）', () => {
    const tz = getTimeZone()
    expect(typeof tz).toBe('string')
    expect(tz.length).toBeGreaterThan(0)
    expect(tz).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC')
  })

  it('Intl 抛错或时区为空时回退 UTC', () => {
    vi.spyOn(Intl, 'DateTimeFormat').mockImplementation(() => {
      throw new Error('no intl')
    })
    expect(getTimeZone()).toBe('UTC')
    vi.restoreAllMocks()
    vi.spyOn(Intl, 'DateTimeFormat').mockImplementation(
      () => ({ resolvedOptions: () => ({ timeZone: '' }) }) as unknown as Intl.DateTimeFormat,
    )
    expect(getTimeZone()).toBe('UTC')
  })
})

describe('prefersReducedMotion', () => {
  it('没有 matchMedia（SSR / Node）时返回 false', () => {
    expect(typeof matchMedia).toBe('undefined')
    expect(prefersReducedMotion()).toBe(false)
  })

  it('查询 (prefers-reduced-motion: reduce) 并按 matches 返回', () => {
    const calls: string[] = []
    vi.stubGlobal(
      'matchMedia',
      vi.fn((q: string) => {
        calls.push(q)
        return { matches: q === '(prefers-reduced-motion: reduce)', media: q }
      }),
    )
    expect(prefersReducedMotion()).toBe(true)
    expect(calls).toEqual(['(prefers-reduced-motion: reduce)'])

    vi.stubGlobal(
      'matchMedia',
      vi.fn(() => ({ matches: false })),
    )
    expect(prefersReducedMotion()).toBe(false)
  })
})
