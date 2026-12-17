import type { ConfirmationGuide, ConfirmationOutcome } from '@zeokeel/api-client'
import { createStore, type StoreApi } from 'zustand/vanilla'

interface Pending {
  guide: ConfirmationGuide
  capability: string
  resolve: (o: ConfirmationOutcome) => void
}

export interface ConfirmState {
  /** 当前显示的确认对话框。 */
  current: { guide: ConfirmationGuide; capability: string } | undefined
  /** 打开确认对话框（api-client 的 ConfirmationHandler），用户决定后返回结果。 */
  request: (guide: ConfirmationGuide, capability: string) => Promise<ConfirmationOutcome>
  /** 关闭当前对话框并返回结果；队列中的下一个随即显示。 */
  resolve: (o: ConfirmationOutcome) => void
}

/** 428 → 打开确认对话框（第 12.3.4 节）。多个并发的确认依次显示；控制台与移动端共用。 */
export function createConfirmStore(): StoreApi<ConfirmState> {
  const queue: Pending[] = []
  const show = (): ConfirmState['current'] => {
    const head = queue[0]
    return head ? { guide: head.guide, capability: head.capability } : undefined
  }
  return createStore<ConfirmState>()((set) => ({
    current: undefined,
    request: (guide, capability) =>
      new Promise<ConfirmationOutcome>((resolve) => {
        queue.push({ guide, capability, resolve })
        set({ current: show() })
      }),
    resolve: (o) => {
      const head = queue.shift()
      if (!head) return
      head.resolve(o)
      set({ current: show() })
    },
  }))
}
