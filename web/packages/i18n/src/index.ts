import i18next, { type i18n } from 'i18next'
import { initReactI18next } from 'react-i18next'
import { enUS, type Messages, zhCN } from './resources.ts'

export { I18nextProvider, useTranslation } from 'react-i18next'
export { type BrandCopy, brandCopy } from './brand.ts'
export { pwaEnUS, pwaMenuEnUS, pwaMenuZhCN, pwaZhCN } from './pwa.ts'
export type { Messages } from './resources.ts'

export const supportedLocales = ['zh-CN', 'en-US'] as const
export type Locale = (typeof supportedLocales)[number]

export const resources: Record<Locale, Messages> = { 'zh-CN': zhCN, 'en-US': enUS }

const isLocale = (l: string): l is Locale => (supportedLocales as readonly string[]).includes(l)

/** createI18n 创建独立的 i18next 实例；未知语言回退到 zh-CN。React 负责转义，插值不再转义。 */
export async function createI18n(lng: string = 'zh-CN'): Promise<i18n> {
  const inst = i18next.createInstance()
  await inst.use(initReactI18next).init({
    lng: isLocale(lng) ? lng : 'zh-CN',
    fallbackLng: 'zh-CN',
    supportedLngs: [...supportedLocales],
    // 每个实例一份副本：addResourceBundle 会把文案深合并进资源对象，不能写进共享的 resources
    resources: {
      'zh-CN': { translation: structuredClone(resources['zh-CN']) },
      'en-US': { translation: structuredClone(resources['en-US']) },
    },
    interpolation: { escapeValue: false },
    returnNull: false,
  })
  return inst
}
