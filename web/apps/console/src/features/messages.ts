import { collectMessages } from './registry.ts'
import type { FeatureMessages } from './types.ts'

/**
 * 首屏文案：自动收集 features/<名>/i18n.ts（约定见 features/README.md），随入口加载——导航标签、外壳与首屏页面
 * （登录、确认、授权、工作台）用到的文案。与路由分开收集，避免文案加载时引入全部页面。
 */
export const messageModules = import.meta.glob<FeatureMessages>('./*/i18n.ts', { eager: true })

export const featureMessages = collectMessages(messageModules)

/**
 * 页面文案：features/<名>/i18n.lazy.ts，不进入口（第 12.2 节、ADR-215）。首次进入按需页面（lazyPage）或按需组件时
 * 由 shared/i18n.ts 的 ensurePageMessages 一次性加载全部功能的页面文案（页面常跨功能复用组件，不按功能细分）。
 */
export const pageMessageLoaders = import.meta.glob<FeatureMessages>('./*/i18n.lazy.ts')

export async function loadPageMessages(): Promise<FeatureMessages['messages']> {
  const loaded = await Promise.all(
    Object.entries(pageMessageLoaders).map(async ([file, load]) => [file, await load()] as const),
  )
  return collectMessages(Object.fromEntries(loaded))
}
