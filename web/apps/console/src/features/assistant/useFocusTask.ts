// 对话深链定位任务卡片（ADR-247）：/assistant/c/<会话>?task=<任务> 打开后滚动到该任务最后一张卡片并短暂高亮。
// 通知、"待我处理" 抽屉与页面都用这一深链；任务不在已加载的消息中时保持原样（停在对话底部）。
import { useEffect, useRef } from 'react'
import { useSearchParams } from 'react-router'

/** 找到某任务在消息流中的最后一个区块（等待卡片通常在末尾）。 */
export function taskAnchor(root: ParentNode, taskId: string): HTMLElement | undefined {
  const all = root.querySelectorAll<HTMLElement>(`[data-task="${CSS.escape(taskId)}"]`)
  return all.length > 0 ? all[all.length - 1] : undefined
}

export function useFocusTask(ready: boolean) {
  const [params] = useSearchParams()
  const task = params.get('task') ?? ''
  const done = useRef('')
  useEffect(() => {
    if (!ready || !task || done.current === task) return
    const el = taskAnchor(document, task)
    if (!el) return
    done.current = task
    requestAnimationFrame(() => el.scrollIntoView({ behavior: 'smooth', block: 'center' }))
    el.classList.add('zk-focus-flash')
    const timer = window.setTimeout(() => el.classList.remove('zk-focus-flash'), 2400)
    return () => window.clearTimeout(timer)
  })
}
