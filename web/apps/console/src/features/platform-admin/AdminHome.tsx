import { CheckCircleOutlined, RightOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import { hasAbility, type SystemStatusOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, usePermissionSet } from '@zeokeel/renderer'
import { cssVar, formatCount, hairline, KpiCard, px, StatusTag, tokens } from '@zeokeel/ui'
import { Skeleton } from 'antd'
import { Link } from 'react-router'
import { useApps } from '../../shared/apps.ts'
import { NavIndex } from '../NavIndex.tsx'
import { type AttentionItem, adminAttention, adminNumbers, type OverviewNumbers } from './adminOverview.ts'
import { useReadiness } from './aiAdminQueries.ts'

function AttentionText({ item }: { item: AttentionItem }) {
  const { t } = useTranslation()
  if (item.readiness) {
    const { item: key, status } = item.readiness
    const base = `readiness.item.${key}`
    const textKey = key === 'price' && !item.models ? `${base}.warnNoName` : `${base}.${status}`
    return (
      <>
        <strong>{t(`${base}.title`)}</strong>
        <span>{t(textKey, { models: item.models ?? '', reason: item.reason ?? '', defaultValue: '' })}</span>
      </>
    )
  }
  if (item.title)
    return (
      <>
        <strong>{item.title}</strong>
        {item.text && <span>{item.text}</span>}
      </>
    )
  return (
    <>
      <strong>{t(`adminOverview.${item.key}`, { count: item.count ?? 0 })}</strong>
      <span>{t(`adminOverview.${item.key}Hint`)}</span>
    </>
  )
}

/** 概览视图（纯展示，便于单测）。 */
export function AdminOverviewView({
  attention,
  numbers,
  loading,
}: {
  attention: readonly AttentionItem[]
  numbers: OverviewNumbers
  loading: boolean
}) {
  const { t } = useTranslation()
  return (
    <section data-zk="admin-overview" style={{ marginBottom: tokens.space[6] }}>
      <div className="zk-grid" style={{ marginBottom: tokens.space[4] }}>
        {numbers.appsTotal !== undefined && (
          <KpiCard
            title={t('adminOverview.appsLive')}
            value={formatCount(numbers.appsLive ?? 0)}
            suffix={`/ ${formatCount(numbers.appsTotal)}`}
            extra={<Link to="/admin/apps">{t('adminOverview.view')}</Link>}
          />
        )}
        {numbers.tokensToday !== undefined && (
          <KpiCard
            title={t('adminOverview.tokensToday')}
            value={formatCount(numbers.tokensToday)}
            suffix="tokens"
            extra={<Link to="/admin/models/billing">{t('adminOverview.view')}</Link>}
          />
        )}
        {numbers.running !== undefined && (
          <KpiCard
            title={t('adminOverview.running')}
            value={formatCount(numbers.running)}
            extra={<Link to="/admin/assistant">{t('adminOverview.view')}</Link>}
          />
        )}
      </div>
      <div className="zk-card" data-zk="admin-attention">
        <h2
          style={{
            margin: `0 0 ${px(tokens.space[3])}`,
            fontSize: tokens.font.size.md,
            fontWeight: tokens.font.weight.semibold,
          }}
        >
          {t('adminOverview.attention')}
          {attention.length > 0 && (
            <span style={{ marginInlineStart: tokens.space[2], color: cssVar('color.textSecondary') }}>
              {attention.length}
            </span>
          )}
        </h2>
        {loading ? (
          <Skeleton active paragraph={{ rows: 2 }} title={false} />
        ) : attention.length === 0 ? (
          <div style={{ display: 'flex', gap: tokens.space[2], color: cssVar('color.textSecondary') }}>
            <CheckCircleOutlined style={{ color: cssVar('color.success') }} />
            {t('adminOverview.allGood')}
          </div>
        ) : (
          <ul style={{ listStyle: 'none', margin: 0, padding: 0 }}>
            {attention.map((i) => (
              <li
                key={i.key}
                data-attention={i.key}
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: tokens.space[3],
                  padding: `${px(tokens.space[2])} 0`,
                  borderTop: hairline(cssVar('color.split')),
                }}
              >
                <StatusTag tone={i.tone} dot>
                  {t(i.tone === 'error' ? 'adminOverview.blocking' : 'adminOverview.warning')}
                </StatusTag>
                <span style={{ flex: 1, minWidth: 0, display: 'flex', flexWrap: 'wrap', columnGap: tokens.space[2] }}>
                  <AttentionText item={i} />
                </span>
                <Link to={i.href} style={{ whiteSpace: 'nowrap' }}>
                  {t('adminOverview.go')} <RightOutlined />
                </Link>
              </li>
            ))}
          </ul>
        )}
      </div>
    </section>
  )
}

/** /admin：管理概览（需要处理 + 关键数字）在上，全部管理入口在下（ADR-487）。每份数据按权限读取。 */
export function AdminHome() {
  const client = useApiClient()
  const perms = usePermissionSet()
  const canAi = hasAbility(perms, 'admin.ai')
  const canSystem = hasAbility(perms, 'admin.system')
  const canApps = hasAbility(perms, 'admin.apps')
  const readiness = useReadiness(canAi)
  const status = useQuery({
    queryKey: ['platform.system.status'],
    queryFn: ({ signal }) => client.call<SystemStatusOutput>('platform.system.status', {}, { signal }),
    enabled: canSystem,
  })
  const apps = useApps()
  const input = {
    readiness: canAi ? readiness.data : undefined,
    status: canSystem ? status.data : undefined,
    apps: canApps ? apps.data : undefined,
  }
  const loading = (canAi && readiness.isPending) || (canSystem && status.isPending) || (canApps && apps.isPending)
  const show = canAi || canSystem || canApps
  return (
    <NavIndex
      group="platform-admin"
      title="admin.title"
      {...(show
        ? {
            intro: (
              <AdminOverviewView attention={adminAttention(input)} numbers={adminNumbers(input)} loading={loading} />
            ),
          }
        : {})}
    />
  )
}
