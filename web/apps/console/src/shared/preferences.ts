import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { UiPreferences } from '@zeokeel/api-client'
import { useApiClient } from '@zeokeel/renderer'

export const PREFERENCES_KEY = ['platform.ui.preferences.get'] as const
/** 全站默认外观（ADR-438）：随 platform.ui.preferences.get 的 defaults.appearance 一起返回，写入这个键，不单独请求。 */
export const SITE_APPEARANCE_KEY = ['platform.ui.appearance.default'] as const

const THEMES = ['light', 'dark', 'system']
const LOCALES = ['zh-CN', 'en-US']
const DENSITY = ['comfortable', 'compact']
const HOMES = ['auto', 'assistant', 'workbench']

/** 偏好值的校验：非法的已知键丢弃，未知键（如列宽）原样保留。 */
export function normalizePreferences(raw: unknown): UiPreferences {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
  const out: UiPreferences = { ...(raw as Record<string, unknown>) }
  const drop = (k: string, ok: boolean) => {
    if (k in out && !ok) delete out[k]
  }
  drop('theme', THEMES.includes(out.theme as string))
  drop('locale', LOCALES.includes(out.locale as string))
  drop('density', DENSITY.includes(out.density as string))
  drop('defaultHome', HOMES.includes(out.defaultHome as string))
  drop('pageSize', Number.isInteger(out.pageSize) && (out.pageSize as number) >= 10 && (out.pageSize as number) <= 200)
  return out
}

/** platform.ui.preferences.get（输出 {preferences}，存储见第 4.5.1 节，输入输出见第 10.13 节）；未登录或失败时为空偏好。 */
export function usePreferences(enabled = true) {
  const client = useApiClient()
  const qc = useQueryClient()
  return useQuery({
    queryKey: PREFERENCES_KEY,
    enabled,
    retry: false,
    queryFn: async () => {
      const out = await client.call<{ preferences?: unknown; defaults?: { appearance?: unknown } }>(
        'platform.ui.preferences.get',
      )
      qc.setQueryData(SITE_APPEARANCE_KEY, out.defaults?.appearance ?? null)
      return normalizePreferences(out.preferences)
    },
  })
}
