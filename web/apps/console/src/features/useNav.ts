import { useQuery } from '@tanstack/react-query'
import { useApiClient, usePermissionSet } from '@zeokeel/renderer'
import { features } from './index.ts'
import { visibleNav } from './nav.ts'
import type { NavGroup, NavItem } from './types.ts'

/** 当前用户可调用的能力（/api/capabilities[?app=]）；与渲染器共用查询键 ['capabilities', app]。 */
export function useCapabilities(app = ''): ReadonlySet<string> | undefined {
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['capabilities', app],
    queryFn: async () => new Set((await client.capabilities(app || undefined)).map((c) => c.id)),
  })
  return q.data
}

/** 某个导航分组中当前用户可见的项（features/*\/routes.tsx 的 nav，按 requires 过滤）。 */
export function useNav(group: NavGroup, app?: string): NavItem[] {
  const perms = usePermissionSet()
  const caps = useCapabilities(app)
  return visibleNav(features.nav, group, {
    ...(app === undefined ? {} : { app }),
    ...(caps ? { caps } : {}),
    ...(perms ? { perms } : {}),
  })
}
