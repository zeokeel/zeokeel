import { createI18n, pwaEnUS, pwaMenuEnUS, pwaMenuZhCN, pwaZhCN } from '@zeokeel/i18n'

/** 移动端的 i18n 实例：通用文案 + 可安装应用的文案（第 12.14 节；后者不在通用资源中，避免进入桌面端首屏）。 */
export async function createMobileI18n(lng: string) {
  const i18n = await createI18n(lng)
  for (const [l, menu, rest] of [
    ['zh-CN', pwaMenuZhCN, pwaZhCN],
    ['en-US', pwaMenuEnUS, pwaEnUS],
  ] as const) {
    i18n.addResourceBundle(l, 'translation', menu, true, false)
    i18n.addResourceBundle(l, 'translation', rest, true, false)
  }
  return i18n
}
