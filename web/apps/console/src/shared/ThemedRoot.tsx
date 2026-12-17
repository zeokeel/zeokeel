import { useTranslation } from '@zeokeel/i18n'
import {
  detectGlass,
  readAppearanceCache,
  resolveScheme,
  useMediaQuery,
  writeAppearanceCache,
  ZkThemeProvider,
} from '@zeokeel/ui'
import enUS from 'antd/locale/en_US'
import zhCN from 'antd/locale/zh_CN'
import { type ReactNode, useEffect, useLayoutEffect, useState } from 'react'
import { appearanceCacheOf, pickAppearanceSource, useSiteAppearance } from './appearance.ts'
import { usePreferences } from './preferences.ts'

const onLogin = () => typeof location !== 'undefined' && location.pathname.startsWith('/login')

/**
 * 设计系统主题（第 12.10 节）+ 个人偏好的明暗、密度与界面语言。
 * 明暗（ADR-129）：light / dark，system 跟随系统（prefers-color-scheme），缺省浅色。
 * 外观（ADR-435、438）：偏好到达前用本地缓存的明暗与外观（避免首屏闪烁），到达后写回缓存；
 * <html data-zk-glass> 标记玻璃是否开启（减少透明度、系统设置、浏览器能力与设备性能）。背景层由外壳按需加载。
 * 应用站点（SiteShell）在其内部按 branding 再包一层主色，沿用这里的明暗。
 */
export function ThemedRoot({ children }: { children: ReactNode }) {
  const { i18n } = useTranslation()
  const login = onLogin()
  const prefsQuery = usePreferences(!login)
  const prefs = prefsQuery.data ?? {}
  const site = useSiteAppearance()
  const [cache] = useState(() => (login ? {} : readAppearanceCache()))
  const source = pickAppearanceSource(login ? {} : prefsQuery.data, site, cache)
  const systemDark = useMediaQuery('(prefers-color-scheme: dark)', false)
  const systemReduce = useMediaQuery('(prefers-reduced-transparency: reduce)', false)
  const scheme = resolveScheme(source.theme, systemDark)
  const reduce = source.appearance.reduceTransparency
  useEffect(() => {
    if (prefs.locale && prefs.locale !== i18n.language) void i18n.changeLanguage(prefs.locale)
  }, [prefs.locale, i18n])
  // 明暗与玻璃开关在首帧绘制前写入 <html>（useLayoutEffect）：默认主题就是液态玻璃，晚一帧会让外壳先闪一下实色
  useLayoutEffect(() => {
    document.documentElement.dataset.zkScheme = scheme
  }, [scheme])
  useLayoutEffect(() => {
    document.documentElement.dataset.zkGlass = detectGlass(reduce) && !systemReduce ? 'on' : 'off'
  }, [reduce, systemReduce])
  useEffect(() => {
    if (prefsQuery.data && !login) writeAppearanceCache(appearanceCacheOf(prefsQuery.data, site))
  }, [prefsQuery.data, site, login])
  return (
    <ZkThemeProvider
      scheme={scheme}
      locale={i18n.language === 'en-US' ? enUS : zhCN}
      density={prefs.density === 'compact' ? 'compact' : 'default'}
    >
      {children}
    </ZkThemeProvider>
  )
}
