// 通知直达任务卡片（ADR-247、ADR-290）：/m/assistant/c/<会话>?task=<任务> 加载后滚动到该任务最后一个区块并短暂高亮。
import { useEffect, useRef } from 'react'
import { useSearchParams } from 'react-router'

/** 该任务在消息流中的最后一个区块下标（等待卡片通常在末尾）；不在已加载消息中时为 -1。 */
export function lastTaskEntryIndex(entries: ReadonlyArray<{ taskId: string }>, taskId: string): number {
  if (!taskId) return -1
  for (let i = entries.length - 1; i >= 0; i--) if (entries[i]?.taskId === taskId) return i
  return -1
}

/** 消息加载完成（ready）后执行一次定位；每个 task 参数只定位一次。条目元素需带 data-entry-index。 */
export function useFocusTask(ready: boolean, entries: ReadonlyArray<{ taskId: string }>) {
  const [params] = useSearchParams()
  const task = params.get('task') ?? ''
  const done = useRef('')
  useEffect(() => {
    if (!ready || !task || done.current === task) return
    const i = lastTaskEntryIndex(entries, task)
    if (i < 0) return
    const el = document.querySelector<HTMLElement>(`[data-entry-index="${i}"]`)
    if (!el) return
    done.current = task
    requestAnimationFrame(() => el.scrollIntoView?.({ behavior: 'smooth', block: 'center' }))
    el.classList.add('m-focus-flash')
    const timer = window.setTimeout(() => el.classList.remove('m-focus-flash'), 2400)
    return () => window.clearTimeout(timer)
  })
}
