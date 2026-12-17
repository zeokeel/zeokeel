import { useEffect, useSyncExternalStore } from 'react'

/**
 * 当前页面的业务上下文（ADR-207，第 21.3.5 节）：列表页发布对象、视图、用户筛选、排序与选中行，详情页发布记录 ID。
 * 站点里的 "问助理" 读取它作为对话上下文；只含条件与 ID，不含数据。
 */
export interface PublishedPageContext {
  app: string
  object?: string
  view?: string
  recordId?: string
  filter?: unknown
  sort?: unknown
  selected?: string[]
}

let current: { token: symbol; ctx: PublishedPageContext } | undefined
const listeners = new Set<() => void>()
const notify = () => {
  for (const l of listeners) l()
}

/** 发布页面上下文；返回撤回函数（只撤回自己发布的那份，页面切换时新旧卸载顺序不影响结果）。 */
export function publishPageContext(ctx: PublishedPageContext): () => void {
  const token = Symbol('page-context')
  current = { token, ctx }
  notify()
  return () => {
    if (current?.token !== token) return
    current = undefined
    notify()
  }
}

export function currentPageContext(): PublishedPageContext | undefined {
  return current?.ctx
}

export function subscribePageContext(listener: () => void): () => void {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

/** 读取当前页面上下文（随页面状态更新）。 */
export function usePageContext(): PublishedPageContext | undefined {
  return useSyncExternalStore(subscribePageContext, currentPageContext, () => undefined)
}

/** 页面组件发布自己的上下文（内容变化时更新，卸载时撤回）。 */
export function usePublishPageContext(ctx: PublishedPageContext | undefined): void {
  const key = ctx ? JSON.stringify(ctx) : ''
  // biome-ignore lint/correctness/useExhaustiveDependencies: 以内容（key）为准，避免每次渲染的新对象反复发布
  useEffect(() => {
    if (!ctx) return
    return publishPageContext(ctx)
  }, [key])
}
