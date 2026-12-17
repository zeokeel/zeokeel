// 侧栏 "我的应用" 与首屏应用卡片共用的查询（ADR-288）：固定的应用（个人偏好）、排序后的应用、每个应用的待办数。

import { useQueryClient } from '@tanstack/react-query'
import type { AppItemV2 } from '@zeokeel/api-client'
import { useApiClient } from '@zeokeel/renderer'
import { PREFERENCES_KEY, usePreferences } from '../../shared/preferences.ts'
import { useTodoCount } from '../../shared/todoQueries.ts'
import { orderApps, PINNED_KEY, parsePinned, togglePinned } from './aiRail.ts'
import { useWorkApps } from './aiworkHooks.ts'

/** 固定的应用：读偏好 assistant.pinnedApps；切换时先改本地缓存再写偏好，写失败时重新读取。 */
export function usePinnedApps(): { pinned: string[]; toggle: (key: string) => void } {
  const client = useApiClient()
  const qc = useQueryClient()
  const prefs = usePreferences()
  const pinned = parsePinned(prefs.data?.[PINNED_KEY])
  const toggle = (key: string) => {
    const next = togglePinned(pinned, key)
    qc.setQueryData(PREFERENCES_KEY, (old: Record<string, unknown> | undefined) => ({ ...old, [PINNED_KEY]: next }))
    void client
      .call('platform.ui.preferences.set', { key: PINNED_KEY, value: next })
      .catch(() => qc.invalidateQueries({ queryKey: PREFERENCES_KEY }))
  }
  return { pinned, toggle }
}

/** 员工可用的应用：固定在前、其余按最近使用；附每个应用的待办数（platform.todo.count.byApp）。 */
export function useOrderedApps(): {
  apps: AppItemV2[]
  pending: boolean
  pinned: string[]
  toggle: (key: string) => void
  todoOf: (key: string) => number
} {
  const { apps, pending } = useWorkApps()
  const { pinned, toggle } = usePinnedApps()
  const todo = useTodoCount()
  const byApp = todo.data?.byApp ?? {}
  return {
    apps: orderApps(apps, pinned),
    pending,
    pinned: pinned.filter((k) => apps.some((a) => a.key === k)),
    toggle,
    todoOf: (key) => byApp[key] ?? 0,
  }
}
