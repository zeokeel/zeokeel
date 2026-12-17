import { useEffect, useState } from 'react'

/**
 * scheduleDebounced：延迟 delayMs 后把 value 写入 set（useDebounced 的定时器部分，可单独用伪定时器测试）。
 * delayMs 非正数或非有限数时立即写入；返回取消函数。
 */
export function scheduleDebounced<T>(value: T, delayMs: number, set: (v: T) => void): () => void {
  if (!Number.isFinite(delayMs) || delayMs <= 0) {
    set(value)
    return () => {}
  }
  const timer = setTimeout(() => set(value), delayMs)
  return () => clearTimeout(timer)
}

/** useDebounced：输入值停止变化 delayMs 毫秒后才更新返回的值（搜索框、引用选择器等输入防抖共用）。 */
export function useDebounced<T>(value: T, delayMs: number): T {
  const [debounced, setDebounced] = useState(value)
  useEffect(() => scheduleDebounced(value, delayMs, setDebounced), [value, delayMs])
  return debounced
}
