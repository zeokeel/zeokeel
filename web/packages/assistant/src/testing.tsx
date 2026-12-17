import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import type { StoreApi } from 'zustand/vanilla'

/** 测试用：在 i18n 上下文中渲染为 HTML。 */
export async function renderHtml(node: ReactNode, lng = 'zh-CN'): Promise<string> {
  const i18n = await createI18n(lng)
  return renderToString(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>)
}

/** 测试用：服务端渲染时 zustand 读取初始状态，这里让它读取当前状态。 */
export function withState<S>(store: StoreApi<S>, patch: Partial<S>): StoreApi<S> {
  store.setState(patch)
  store.getInitialState = store.getState
  return store
}
