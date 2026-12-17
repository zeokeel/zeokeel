import { useQuery } from '@tanstack/react-query'
import type { UiPreferences } from '@zeokeel/api-client'
import { type AppearanceCache, type EffectiveAppearance, effectiveAppearance } from '@zeokeel/ui'
import { SITE_APPEARANCE_KEY } from './preferences.ts'

/** 全站默认外观（只读观察者：数据由 usePreferences 写入；未加载时为 undefined）。 */
export function useSiteAppearance(): unknown {
  return useQuery<unknown>({ queryKey: SITE_APPEARANCE_KEY, queryFn: () => null, enabled: false }).data
}

/**
 * 首屏前的外观来源（ADR-438）：服务端偏好到达前用本地缓存，避免先浅后深的闪烁；到达后以服务端为准。
 * 登录页不读偏好（固定浅色），也不用缓存。
 */
export function pickAppearanceSource(
  prefs: UiPreferences | undefined,
  site: unknown,
  cache: AppearanceCache,
): { theme: string | undefined; appearance: EffectiveAppearance } {
  if (prefs) {
    return {
      theme: typeof prefs.theme === 'string' ? prefs.theme : undefined,
      appearance: effectiveAppearance(prefs.appearance, site),
    }
  }
  return { theme: cache.theme, appearance: effectiveAppearance(cache.appearance, cache.site) }
}

/** 偏好到达后要写回缓存的内容。 */
export function appearanceCacheOf(prefs: UiPreferences, site: unknown): AppearanceCache {
  const out: AppearanceCache = {}
  if (typeof prefs.theme === 'string') out.theme = prefs.theme
  if (prefs.appearance !== undefined) out.appearance = prefs.appearance
  if (site) out.site = site
  return out
}
