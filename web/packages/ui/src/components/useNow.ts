import { useMemo, useSyncExternalStore } from 'react'

/** NowClock：可订阅的时钟源（createNowClock 创建）；getSnapshot 返回上一次 tick 的时刻（毫秒）。 */
export interface NowClock {
  subscribe(listener: () => void): () => void
  getSnapshot(): number
}

/**
 * createNowClock：每 intervalMs 毫秒把快照推进到当前时刻并通知订阅者；没有订阅者时停表。
 * enabled 为 false、intervalMs 非正数或非有限数时不启动定时器（快照保持初始时刻）。
 * 时计逻辑独立于 React，可用伪定时器直接单测。
 */
export function createNowClock(intervalMs = 1000, enabled = true, now: () => number = Date.now): NowClock {
  let snapshot = now()
  let timer: ReturnType<typeof setInterval> | undefined
  const listeners = new Set<() => void>()
  const stop = () => {
    if (timer !== undefined) {
      clearInterval(timer)
      timer = undefined
    }
  }
  const tick = () => {
    snapshot = now()
    for (const l of listeners) l()
  }
  return {
    subscribe(listener) {
      listeners.add(listener)
      if (enabled && Number.isFinite(intervalMs) && intervalMs > 0 && timer === undefined) {
        snapshot = now()
        timer = setInterval(tick, intervalMs)
      }
      return () => {
        listeners.delete(listener)
        if (listeners.size === 0) stop()
      }
    },
    getSnapshot: () => snapshot,
  }
}

/**
 * useNow：每 intervalMs 毫秒刷新一次的当前时间（毫秒时间戳）；enabled 为 false 时冻结，不启动定时器。
 * 用 "已用时"、倒计时、过期判断等每秒刷新的显示（桌面确认面板、浏览器待确认卡片、助理处理过程共用）。
 */
export function useNow(intervalMs = 1000, enabled = true): number {
  const clock = useMemo(() => createNowClock(intervalMs, enabled), [intervalMs, enabled])
  return useSyncExternalStore(clock.subscribe, clock.getSnapshot, clock.getSnapshot)
}
