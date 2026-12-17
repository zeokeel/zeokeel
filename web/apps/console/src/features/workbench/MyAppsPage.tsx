import { PlusOutlined } from '@ant-design/icons'
import type { AppItemV2 } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { usePermissionSet } from '@zeokeel/renderer'
import { AppCard, type AppStage, appStage, EmptyState, ErrorState, PageHeader, tokens } from '@zeokeel/ui'
import { Button, Input, Segmented, Skeleton } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { useApps } from '../../shared/apps.ts'
import { useRecent } from '../../shared/recent.ts'
import { byRecentActivity, cardLinks, searchConsole } from '../../shared/workbenchLogic.ts'
import { useConsoleContext } from '../../shell/useConsole.ts'

function AppsGrid({ apps }: { apps: readonly AppItemV2[] }) {
  const perms = usePermissionSet()
  return (
    <div className="zk-grid">
      {apps.map((a) => (
        <AppCard key={a.key} app={a} {...cardLinks(a, perms)} />
      ))}
    </div>
  )
}

type Filter = 'all' | 'building' | 'pending' | 'live'

/** 按阶段筛选（停用、创建中只在 "全部" 中出现）。 */
export function filterApps<T extends AppItemV2>(apps: readonly T[], filter: Filter, q: string): T[] {
  const byText = q.trim() ? searchConsole(q, apps, []).apps : [...apps]
  return filter === 'all' ? byText : byText.filter((a) => appStage(a) === (filter as AppStage))
}

/** /apps：我的应用（全部，带搜索与阶段筛选）。 */
export function MyAppsPage() {
  const { t } = useTranslation()
  const ctx = useConsoleContext()
  const apps = useApps()
  const [q, setQ] = useState('')
  const [filter, setFilter] = useState<Filter>('all')
  const recent = useRecent()
  const list = byRecentActivity((apps.data ?? []) as AppItemV2[], recent.items)
  const shown = filterApps(list, filter, q)
  const builder = ctx.canBuild
  return (
    <div className="zk-container-wide" data-page="my-apps">
      <PageHeader
        title={t('workbench.allAppsTitle')}
        description={t('workbench.allAppsHint')}
        actions={
          ctx.canCreate ? (
            <Link to="/new" tabIndex={-1}>
              <Button type="primary" icon={<PlusOutlined />}>
                {t('shell.newApp')}
              </Button>
            </Link>
          ) : undefined
        }
      />
      {list.length > 0 && (
        <div
          style={{
            display: 'flex',
            gap: tokens.space[3],
            alignItems: 'center',
            flexWrap: 'wrap',
            marginBottom: tokens.space[4],
          }}
        >
          {builder && (
            <Segmented<Filter>
              value={filter}
              onChange={setFilter}
              options={[
                { value: 'all', label: t('workbench.filterAll') },
                { value: 'building', label: t('workbench.filterBuilding') },
                { value: 'pending', label: t('workbench.filterPending') },
                { value: 'live', label: t('workbench.filterLive') },
              ]}
            />
          )}
          <Input.Search
            allowClear
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder={t('workbench.appsSearch')}
            aria-label={t('workbench.appsSearch')}
            style={{ width: 280 }}
          />
        </div>
      )}
      {apps.error ? (
        <div className="zk-section">
          <ErrorState error={apps.error} onRetry={() => void apps.refetch()} />
        </div>
      ) : apps.isPending ? (
        <Skeleton active />
      ) : list.length === 0 ? (
        <div className="zk-section">
          {builder ? (
            <EmptyState
              size="large"
              illustration="apps"
              title={t('workbench.emptyBuilder')}
              description={t('workbench.emptyBuilderHint')}
              action={
                ctx.canCreate ? (
                  <Link to="/new" tabIndex={-1}>
                    <Button type="primary" size="large">
                      {t('shell.newApp')}
                    </Button>
                  </Link>
                ) : undefined
              }
              secondary={
                <Link to="/templates" tabIndex={-1}>
                  <Button size="large">{t('workbench.browseTemplates')}</Button>
                </Link>
              }
            />
          ) : (
            <EmptyState
              size="large"
              illustration="apps"
              title={t('workbench.emptyUser')}
              description={t('workbench.emptyUserHint')}
            />
          )}
        </div>
      ) : shown.length === 0 ? (
        <div className="zk-section">
          <EmptyState
            illustration="search"
            title={t('workbench.noMatch')}
            description={t('workbench.noMatchHint')}
            action={
              <Button
                onClick={() => {
                  setQ('')
                  setFilter('all')
                }}
              >
                {t('workbench.clearFilter')}
              </Button>
            }
          />
        </div>
      ) : (
        <AppsGrid apps={shown} />
      )}
    </div>
  )
}
