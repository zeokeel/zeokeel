import { useQuery } from '@tanstack/react-query'
import type { AppItemV2 } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { AppIcon, byRecentActivity, EmptyState, recentVisits } from '@zeokeel/ui'
import { List, PullToRefresh, Tag } from 'antd-mobile'
import { useNavigate } from 'react-router'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { appPath } from '../paths.ts'
import { usePreferences } from '../theme.tsx'

export function useApps() {
  const client = useApiClient()
  return useQuery({
    queryKey: ['platform.app.list'],
    queryFn: async ({ signal }) =>
      (await client.call<{ items: AppItemV2[] }>('platform.app.list', {}, { signal })).items,
  })
}

/** 本人最近访问（个人偏好 recent，由控制台与应用站点写入）；读取失败时按无访问记录排序。 */
function useRecentVisits() {
  return recentVisits(usePreferences().data?.recent)
}

/** 首页：我的应用，按最近使用排序（与控制台工作台一致，第 12.11.2 节）。 */
export function AppsPage() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const apps = useApps()
  const recent = useRecentVisits()
  const list = apps.data ? byRecentActivity(apps.data, recent) : undefined
  return (
    <Page title={t('app.myApps')} back={false}>
      <PullToRefresh onRefresh={async () => void (await apps.refetch())}>
        {apps.error && <ErrorView error={apps.error} onRetry={() => void apps.refetch()} />}
        {apps.isPending && <Loading />}
        {list?.length === 0 && <EmptyState illustration="apps" title={t('app.noApps')} />}
        {list && list.length > 0 && (
          <List>
            {list.map((a) => (
              <List.Item
                key={a.key}
                data-app-key={a.key}
                // 与桌面工作台同一个应用图标（Logo，或图标 / 首字 + 品牌色底块，ADR-145）
                prefix={
                  <AppIcon
                    name={a.name}
                    icon={a.branding?.icon}
                    logo={a.branding?.logo}
                    color={a.branding?.primaryColor}
                    size={36}
                  />
                }
                description={a.description || undefined}
                onClick={() => navigate(appPath(a.key))}
                extra={
                  a.status !== 'active' && t(`zk.app.${a.status}`, { defaultValue: '' }) ? (
                    <Tag>{t(`zk.app.${a.status}`)}</Tag>
                  ) : undefined
                }
              >
                {a.name}
              </List.Item>
            ))}
          </List>
        )}
      </PullToRefresh>
    </Page>
  )
}
