import { useQueryClient } from '@tanstack/react-query'
import type { RecentEntry } from '@zeokeel/api-client'
import { useApiClient } from '@zeokeel/renderer'
import { useCallback } from 'react'
import { PREFERENCES_KEY, usePreferences } from './preferences.ts'
import { parseRecent, pushRecent } from './workbenchLogic.ts'

/** 个人偏好中 "最近访问" 的键（第 12.11.2 节）。 */
export const RECENT_KEY = 'recent'

/** 最近访问（个人偏好 recent，按时间倒序，≤ 20 条）；标题不含记录 ID（recentTitle）。 */
export function useRecent(): { items: RecentEntry[]; isPending: boolean; error: unknown } {
  const q = usePreferences()
  const items = parseRecent(q.data?.[RECENT_KEY]).map((e) => ({ ...e, title: recentTitle(e) }))
  return { items, isPending: q.isPending, error: q.error }
}

/** 显示用标题：旧版本记为 "对象名 记录 ID"，去掉末尾的记录 ID（记录 ID 对用户没有意义）。 */
export function recentTitle(e: RecentEntry): string {
  if (!e.id) return e.title
  const suffix = ` ${e.id}`
  return e.title.endsWith(suffix) ? e.title.slice(0, -suffix.length) || e.title : e.title
}

/**
 * 记一次访问（打开应用、记录时调用；应用站点在路由变化时调用）。写入失败不影响页面。
 * 例：`record({app, env: 'prod', object, id, title})`。
 */
export function useRecordRecent(): (e: Omit<RecentEntry, 'at'> & { at?: string }) => void {
  const client = useApiClient()
  const qc = useQueryClient()
  const prefs = usePreferences()
  return useCallback(
    (e) => {
      const entry: RecentEntry = { ...e, at: e.at ?? new Date().toISOString() }
      const next = pushRecent(parseRecent(prefs.data?.[RECENT_KEY]), entry)
      qc.setQueryData(PREFERENCES_KEY, { ...(prefs.data ?? {}), [RECENT_KEY]: next })
      void client.call('platform.ui.preferences.set', { key: RECENT_KEY, value: next }).catch(() => {})
    },
    [client, qc, prefs.data],
  )
}

/** 最近访问项的地址：正式版 /a、测试版 /t；有对象与记录时打开记录详情。 */
export function recentHref(e: RecentEntry): string {
  const enc = encodeURIComponent
  const base = `/${e.env === 'test' ? 't' : 'a'}/${enc(e.app)}`
  if (e.object && e.id) return `${base}/objects/${enc(e.object)}/${enc(e.id)}`
  if (e.object) return `${base}/objects/${enc(e.object)}`
  return base
}
