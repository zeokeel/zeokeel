import { Skeleton } from 'antd'
import type { ComponentType } from 'react'
import { ensurePageMessages } from '../shared/i18n.ts'

/** 按需加载页面直接打开时、模块下载完成之前的占位（React Router 的 HydrateFallback）。 */
export function PageFallback() {
  return <Skeleton active />
}

/**
 * withPageMessages：下载按需模块的同时加载页面文案（features/*\/i18n.lazy.ts，ADR-215），两者都就绪才返回。
 * 按需组件（React.lazy）也要包一层：`lazy(() => withPageMessages(import('./X.tsx')))`。
 */
export async function withPageMessages<M>(load: Promise<M>): Promise<M> {
  const [m] = await Promise.all([load, ensurePageMessages()])
  return m
}

/**
 * 路由按需加载（第 12.2 节）：页面模块单独成块，首次进入该路由时才下载；首屏只含登录页与工作台。
 * 用法：`{ id, path, ...lazyPage(() => import('./XPage.tsx'), (m) => m.XPage) }`。
 * 同一模块导出的多个页面共用一个块（import() 的目标相同）。页面文案随页面一起加载。
 */
export function lazyPage<M>(load: () => Promise<M>, pick: (m: M) => ComponentType) {
  return {
    lazy: async () => ({ Component: pick(await withPageMessages(load())) }),
    HydrateFallback: PageFallback,
  }
}
