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
import { type ReactNode, useEffect, useLayoutEffect, useState, useSyncExternalStore } from 'react'
import { appearanceCacheOf, pickAppearanceSource, useSiteAppearance } from './appearance.ts'
import { usePreferences } from './preferences.ts'

/** 当前路径的来源：ThemedRoot 在 RouterProvider 之外，读不到路由上下文，经它订阅路径变化。 */
export interface PathSource {
  get(): string
  subscribe(onChange: () => void): () => void
}

/** 只读 location、不订阅（测试与没有路由的场景）。 */
const windowPath: PathSource = {
  get: () => (typeof location === 'undefined' ? '/' : location.pathname),
  subscribe: () => () => {},
}

/** 数据路由（createBrowserRouter）的路径：SPA 内导航（如登录成功后跳转）也通知，不必刷新（ADR-480）。 */
export function routerPath(router: {
  state: { location: { pathname: string } }
  subscribe(fn: (state: { location: { pathname: string } }) => void): () => void
}): PathSource {
  return {
    get: () => router.state.location.pathname,
    subscribe: (onChange) => router.subscribe(() => onChange()),
  }
}

/**
 * 设计系统主题（第 12.10 节）+ 个人偏好的明暗、密度与界面语言。
 * 明暗（ADR-129）：light / dark，system 跟随系统（prefers-color-scheme），缺省浅色。
 * 外观（ADR-435、438）：偏好到达前用本地缓存的明暗与外观（避免首屏闪烁），到达后写回缓存；
 * <html data-zk-glass> 标记玻璃是否开启：默认实底，只有本人开启沉浸外观（或认证页品牌场景）且未减少透明度、
 * 系统未要求、浏览器支持、设备性能足够时为 on（ADR-553）。背景层由外壳按需加载。
 * 应用站点（SiteShell）在其内部按 branding 再包一层主色，沿用这里的明暗。
 */
export function ThemedRoot({ children, path = windowPath }: { children: ReactNode; path?: PathSource }) {
  const { i18n } = useTranslation()
  const pathname = useSyncExternalStore(path.subscribe, path.get, path.get)
  const login = pathname.startsWith('/login')
  // 登录 / 确认 / 授权页是固定的品牌场景（第 12.11.1 节），不受个人外观偏好影响，仍使用液态玻璃（ADR-553）
  const authScene = /^\/(?:login|confirm|consent)(?:\/|$)/.test(pathname)
  const prefsQuery = usePreferences(!login)
  const prefs = prefsQuery.data ?? {}
  const site = useSiteAppearance()
  const [storedCache] = useState(() => readAppearanceCache())
  const cache = login ? {} : storedCache
  const source = pickAppearanceSource(login ? {} : prefsQuery.data, site, cache)
  const systemDark = useMediaQuery('(prefers-color-scheme: dark)', false)
  const systemReduce = useMediaQuery('(prefers-reduced-transparency: reduce)', false)
  const scheme = resolveScheme(source.theme, systemDark)
  const reduce = source.appearance.reduceTransparency
  const immersive = authScene || source.appearance.immersive
  useEffect(() => {
    if (prefs.locale && prefs.locale !== i18n.language) void i18n.changeLanguage(prefs.locale)
  }, [prefs.locale, i18n])
  // 明暗与玻璃开关在首帧绘制前写入 <html>（useLayoutEffect）：晚一帧会让沉浸外观先闪一下实色
  useLayoutEffect(() => {
    document.documentElement.dataset.zkScheme = scheme
  }, [scheme])
  useLayoutEffect(() => {
    document.documentElement.dataset.zkGlass = detectGlass(immersive, reduce) && !systemReduce ? 'on' : 'off'
  }, [immersive, reduce, systemReduce])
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
