import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { UiBackgroundImage } from '@zeokeel/api-client'
import { useApiClient } from '@zeokeel/renderer'
import {
  type BrandingTheme,
  backdropBounds,
  backdropModel,
  builtinBounds,
  type ColorScheme,
  cssVarsText,
  detectGlass,
  effectiveAppearance,
  glassCss,
  imageScope,
  installGlassRuntime,
  mobileComponentText,
  mobileThemeText,
  pageScrim,
  readAppearanceCache,
  resolveScheme,
  themeTokens,
  useMediaQuery,
  writeAppearanceCache,
} from '@zeokeel/ui'
import { createContext, type ReactNode, useContext, useEffect, useState } from 'react'

/** 个人偏好（与 "我的应用" 的最近访问共用同一查询）。 */
export const PREFERENCES_KEY = ['platform.ui.preferences.get'] as const
/** 全站默认外观（ADR-438）：随 preferences.get 的 defaults.appearance 返回，写入这个键。 */
export const SITE_APPEARANCE_KEY = ['platform.ui.appearance.default'] as const

/** platform.ui.preferences.get 的偏好对象；读取失败时为空。 */
export function usePreferences(enabled = true) {
  const client = useApiClient()
  const qc = useQueryClient()
  return useQuery({
    queryKey: PREFERENCES_KEY,
    enabled,
    queryFn: async ({ signal }) => {
      const out = await client.call<{ preferences?: Record<string, unknown>; defaults?: { appearance?: unknown } }>(
        'platform.ui.preferences.get',
        {},
        { signal },
      )
      qc.setQueryData(SITE_APPEARANCE_KEY, out.defaults?.appearance ?? null)
      return out.preferences ?? {}
    },
  })
}

/** 全站默认外观（只读观察者）。 */
export function useSiteAppearance(): unknown {
  return useQuery<unknown>({ queryKey: SITE_APPEARANCE_KEY, queryFn: () => null, enabled: false }).data
}

/**
 * 移动端主题规则文本（ADR-127、ADR-147）：--zk-* 设计变量 + antd-mobile 的 --adm-* 变量（同一份 token），
 * antd-mobile 里写死颜色的组件（NoticeBar）改走令牌（fix8 X1），并声明 color-scheme（原生控件、滚动条随之切换）。branding 只替换主色（暗色下向白色提亮到 4.5:1）。
 */
export function mobileThemeCss(scheme: ColorScheme, branding?: BrandingTheme | null): string {
  const t = themeTokens(scheme)
  return `${cssVarsText(t, branding)}${mobileThemeText(t, branding)}${mobileComponentText(t)}:root{color-scheme:${scheme}}${glassCss(t)}`
}

const SchemeContext = createContext<ColorScheme>('light')

/** 当前明暗方案（应用站点按它生成 branding 主色变量）。 */
export function useMobileScheme(): ColorScheme {
  return useContext(SchemeContext)
}

/**
 * 移动端主题根组件：按个人偏好 theme（light / dark / system，跟随 prefers-color-scheme）选择明暗（ADR-147）。
 * enabled 为假时（登录页、公开表单页）不读偏好，固定浅色。
 * 在 <html> 上标记 data-zk-scheme 与 antd-mobile 的 data-prefers-color-scheme。
 */
export function MobileTheme({ enabled, children }: { enabled: boolean; children: ReactNode }) {
  const prefs = usePreferences(enabled)
  const site = useSiteAppearance()
  // 偏好到达前先用本地缓存的明暗与外观，避免首屏先浅后深（ADR-438）
  const [cache] = useState(() => (enabled ? readAppearanceCache() : {}))
  const systemDark = useMediaQuery('(prefers-color-scheme: dark)', false)
  const systemReduce = useMediaQuery('(prefers-reduced-transparency: reduce)', false)
  const loaded = enabled ? prefs.data : undefined
  const theme = enabled ? (loaded ? loaded.theme : cache.theme) : undefined
  const scheme = resolveScheme(typeof theme === 'string' ? theme : undefined, systemDark)
  const appearance = enabled
    ? loaded
      ? effectiveAppearance(loaded.appearance, site)
      : effectiveAppearance(cache.appearance, cache.site)
    : effectiveAppearance(undefined, undefined)
  const reduce = appearance.reduceTransparency
  const immersive = appearance.immersive
  useEffect(() => {
    const el = document.documentElement
    el.dataset.zkScheme = scheme
    el.dataset.prefersColorScheme = scheme
  }, [scheme])
  useEffect(() => {
    document.documentElement.dataset.zkGlass = detectGlass(immersive, reduce) && !systemReduce ? 'on' : 'off'
  }, [immersive, reduce, systemReduce])
  // 液态玻璃运行时：性能分档、触点光与按压弹性（幂等，ADR-478）
  useEffect(() => {
    installGlassRuntime()
  }, [])
  useEffect(() => {
    if (!enabled || !loaded) return
    writeAppearanceCache({
      ...(typeof loaded.theme === 'string' ? { theme: loaded.theme } : {}),
      ...(loaded.appearance !== undefined ? { appearance: loaded.appearance } : {}),
      ...(site ? { site } : {}),
    })
  }, [enabled, loaded, site])
  return (
    <SchemeContext.Provider value={scheme}>
      <style data-zk="m-theme">{mobileThemeCss(scheme)}</style>
      {enabled && appearance.background !== 'plain' && <MobileBackdrop scheme={scheme} />}
      {children}
    </SchemeContext.Provider>
  )
}

/**
 * 移动端背景（ADR-439）：没有侧栏与内容层，背景之上整屏叠一层页面底色（不透明度按文字对比度计算），
 * 顶栏、底部标签栏与弹层为玻璃；"我的图片" 由电脑端上传，手机上只显示。
 */
function MobileBackdrop({ scheme }: { scheme: ColorScheme }) {
  const client = useApiClient()
  const prefs = usePreferences()
  const site = useSiteAppearance()
  const a = effectiveAppearance(prefs.data?.appearance, site)
  const scope = imageScope(a)
  const img = useQuery({
    queryKey: ['platform.ui.background.get', scope ?? 'none'],
    enabled: !!scope,
    staleTime: Number.POSITIVE_INFINITY,
    queryFn: ({ signal }) => client.call<UiBackgroundImage>('platform.ui.background.get', { scope }, { signal }),
  }).data
  const t = themeTokens(scheme)
  const model = backdropModel(a, t, img?.dataUri ? { dataUri: img.dataUri, stats: img.stats } : undefined)
  const on = !!model
  useEffect(() => {
    const el = document.documentElement
    if (on) el.dataset.zkBg = 'image'
    else delete el.dataset.zkBg
    return () => {
      delete el.dataset.zkBg
    }
  }, [on])
  if (!model) return null
  // 页面遮罩：内置背景按颜色界限、自定义按亮度统计（模糊与淡化之后）计算
  const bounds =
    a.background === 'custom'
      ? backdropBounds(t, img?.stats ?? null, a.blur, a.dim)
      : builtinBounds(a.background, scheme)
  const s = pageScrim(t, bounds, a.background === 'custom' ? 4.7 : 4.5)
  const scrim = 100 - ((100 - model.dim) * (100 - s)) / 100
  return (
    <div className="m-backdrop" aria-hidden="true" data-zk="backdrop">
      <div
        className="m-backdrop-img"
        style={{ backgroundImage: model.url, ...(model.blur ? { filter: `blur(${model.blur}px)` } : {}) }}
      />
      <div className="m-backdrop-scrim" style={{ opacity: scrim / 100 }} />
    </div>
  )
}
