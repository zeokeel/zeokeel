import { createI18n } from '@zeokeel/i18n'
import { featureMessages, loadPageMessages } from '../features/messages.ts'
import type { FeatureMessages } from '../features/types.ts'

type Bundle = FeatureMessages['messages']
type I18n = Awaited<ReturnType<typeof createI18n>>

function addBundle(i18n: I18n, bundle: Bundle): void {
  for (const l of ['zh-CN', 'en-US'] as const) {
    // 核心文案优先，不被覆盖
    i18n.addResourceBundle(l, 'translation', bundle[l], true, false)
  }
}

/** 等待页面文案的实例（入口创建的那一个）。 */
const deferred = new Set<I18n>()
let pageBundle: Bundle | undefined
let pending: Promise<void> | undefined

/**
 * ensurePageMessages：加载各功能的页面文案（features/*\/i18n.lazy.ts）并加入入口的 i18n 实例；只加载一次。
 * 由 lazyPage 与按需组件在模块下载时一并等待，页面首次渲染时文案已就绪（第 12.2 节、ADR-215）。
 */
export function ensurePageMessages(): Promise<void> {
  pending ??= loadPageMessages().then(
    (bundle) => {
      pageBundle = bundle
      for (const i18n of deferred) addBundle(i18n, bundle)
      deferred.clear()
    },
    (e: unknown) => {
      pending = undefined // 下载失败（网络）时允许下次重试
      throw e
    },
  )
  return pending
}

export interface ConsoleI18nOptions {
  /** 入口使用：只加首屏文案，页面文案由 ensurePageMessages 按需加入。缺省（测试等）立即加入全部文案。 */
  deferPageMessages?: boolean
}

/** createConsoleI18n：@zeokeel/i18n 的实例 + 各功能目录的文案（features/*\/i18n.ts 与 i18n.lazy.ts）。 */
export async function createConsoleI18n(lng: string, opts: ConsoleI18nOptions = {}) {
  const i18n = await createI18n(lng)
  addBundle(i18n, featureMessages)
  if (!opts.deferPageMessages) addBundle(i18n, await loadPageMessages())
  else if (pageBundle) addBundle(i18n, pageBundle)
  else deferred.add(i18n)
  return i18n
}
