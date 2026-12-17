import { renderToString } from 'react-dom/server'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { scheduleDebounced, useDebounced } from './useDebounced.ts'
import { createNowClock, useNow } from './useNow.ts'

function NowProbe({ enabled }: { enabled: boolean }) {
  return <span data-now={useNow(1000, enabled)} />
}

function DebouncedProbe({ value }: { value: string }) {
  return <span data-v={useDebounced(value, 300)} />
}

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('createNowClock（useNow 的时计逻辑，伪定时器）', () => {
  it('初始快照为当前时刻；订阅后每 intervalMs 推进并通知订阅者', () => {
    vi.useFakeTimers()
    let now = 1000
    const clock = createNowClock(1000, true, () => now)
    expect(clock.getSnapshot()).toBe(1000)
    const listener = vi.fn()
    const off = clock.subscribe(listener)
    expect(clock.getSnapshot()).toBe(1000)
    now = 2000
    vi.advanceTimersByTime(999)
    expect(listener).not.toHaveBeenCalled()
    expect(clock.getSnapshot()).toBe(1000)
    vi.advanceTimersByTime(1)
    expect(listener).toHaveBeenCalledTimes(1)
    expect(clock.getSnapshot()).toBe(2000)
    now = 3000
    vi.advanceTimersByTime(1000)
    expect(listener).toHaveBeenCalledTimes(2)
    expect(clock.getSnapshot()).toBe(3000)
    off()
    now = 4000
    vi.advanceTimersByTime(5000)
    expect(listener).toHaveBeenCalledTimes(2)
    expect(clock.getSnapshot()).toBe(3000)
  })

  it('多个订阅者共享一个定时器；最后一个退订后停表', () => {
    vi.useFakeTimers()
    let now = 0
    const clock = createNowClock(500, true, () => now)
    const a = vi.fn()
    const b = vi.fn()
    const offA = clock.subscribe(a)
    const offB = clock.subscribe(b)
    now = 500
    vi.advanceTimersByTime(500)
    expect(a).toHaveBeenCalledTimes(1)
    expect(b).toHaveBeenCalledTimes(1)
    offA()
    now = 1000
    vi.advanceTimersByTime(500)
    expect(a).toHaveBeenCalledTimes(1)
    expect(b).toHaveBeenCalledTimes(2)
    offB()
    now = 1500
    vi.advanceTimersByTime(5000)
    expect(b).toHaveBeenCalledTimes(2)
  })

  it('enabled=false、intervalMs 非正数或非有限数时不启动定时器', () => {
    vi.useFakeTimers()
    let now = 100
    for (const [ms, enabled] of [
      [1000, false],
      [0, true],
      [-5, true],
      [Number.NaN, true],
    ] as const) {
      const clock = createNowClock(ms, enabled, () => now)
      const listener = vi.fn()
      const off = clock.subscribe(listener)
      now = 9999
      vi.advanceTimersByTime(10000)
      expect(listener).not.toHaveBeenCalled()
      expect(clock.getSnapshot()).toBe(100)
      off()
      now = 100
    }
  })
})

describe('useNow', () => {
  it('服务端渲染返回当前时间（毫秒时间戳）', () => {
    vi.useFakeTimers()
    const t = new Date('2026-12-17T00:00:00Z')
    vi.setSystemTime(t)
    expect(renderToString(<NowProbe enabled />)).toContain(`data-now="${t.getTime()}"`)
    expect(renderToString(<NowProbe enabled={false} />)).toContain(`data-now="${t.getTime()}"`)
  })
})

describe('scheduleDebounced（useDebounced 的定时器逻辑，伪定时器）', () => {
  it('延迟 delayMs 后以最新值调用 set；取消后不调用', () => {
    vi.useFakeTimers()
    const set = vi.fn()
    const cancel = scheduleDebounced('a', 300, set)
    vi.advanceTimersByTime(299)
    expect(set).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1)
    expect(set).toHaveBeenCalledTimes(1)
    expect(set).toHaveBeenCalledWith('a')

    const set2 = vi.fn()
    const cancel2 = scheduleDebounced('b', 300, set2)
    cancel2()
    vi.advanceTimersByTime(1000)
    expect(set2).not.toHaveBeenCalled()
    expect(typeof cancel).toBe('function')
  })

  it('delayMs 为 0、负数或非有限数时立即写入', () => {
    for (const ms of [0, -1, Number.NaN, Number.POSITIVE_INFINITY]) {
      const set = vi.fn()
      scheduleDebounced('now', ms, set)
      expect(set).toHaveBeenCalledWith('now')
    }
  })
})

describe('useDebounced', () => {
  it('服务端渲染立即返回当前值（不等定时器）', () => {
    expect(renderToString(<DebouncedProbe value="abc" />)).toContain('data-v="abc"')
  })

  it('prefersReducedMotion 从 ui 的 useMedia 可导出（与 api-client 一致）', async () => {
    const media = await import('./useMedia.ts')
    expect(typeof media.prefersReducedMotion).toBe('function')
    expect(media.prefersReducedMotion()).toBe(false)
  })
})
