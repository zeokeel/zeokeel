import { AppstoreOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import type { AppListOutput } from '@zeokeel/api-client'
import { useApiClient } from '@zeokeel/renderer'
import type { MenuProps } from 'antd'
import { Link } from 'react-router'
import { type SiteAppListItem, switchableApps } from './logic.ts'

/** 用户菜单中的 "切换应用"：可访问的应用 ≥ 2 时列出其他应用，直接跳到对方站点（第 12.12.2 节）。 */
export function useSwitchAppItems(current: string, t: (k: string) => string): NonNullable<MenuProps['items']> {
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['platform.app.list', 'site-switch'],
    queryFn: ({ signal }) => client.call<AppListOutput>('platform.app.list', {}, { signal }),
    staleTime: 60_000,
  })
  const others = switchableApps((q.data?.items ?? []) as SiteAppListItem[], current)
  if (others.length === 0) return []
  return [
    {
      key: 'switch',
      icon: <AppstoreOutlined />,
      label: t('site.switchApp'),
      children: others.map((a) => ({
        key: `switch:${a.key}`,
        label: <Link to={`/a/${encodeURIComponent(a.key)}`}>{a.branding?.title || a.name}</Link>,
      })),
    },
  ]
}
