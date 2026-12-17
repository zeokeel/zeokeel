import { useQuery } from '@tanstack/react-query'
import type { AppUsageOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, KpiCard, PageHeader, StatusTag, TimeText, tokens } from '@zeokeel/ui'
import { List, Skeleton, Table, Typography } from 'antd'
import { useParams } from 'react-router'
import { useAppInfo } from './api.ts'
import './appUsage.css'
import { appUsageKey, barHeights, failurePct, hasAnyUsage, trendOf } from './appUsage.ts'

const BAR_H = 36

/** 30 天迷你柱状图（每天一根；读屏读取汇总说明）。 */
function MiniBars({ values, label, color }: { values: readonly number[]; label: string; color?: string }) {
  const hs = barHeights(values, BAR_H)
  const w = 6
  const gap = 2
  return (
    <svg
      role="img"
      aria-label={label}
      width="100%"
      height={BAR_H}
      viewBox={`0 0 ${hs.length * (w + gap)} ${BAR_H}`}
      preserveAspectRatio="none"
      style={{ display: 'block' }}
    >
      {hs.map((h, i) => (
        <rect
          // biome-ignore lint/suspicious/noArrayIndexKey: 按日期顺序的固定柱
          key={i}
          x={i * (w + gap)}
          y={BAR_H - h}
          width={w}
          height={h}
          rx={1}
          fill={color ?? cssVar('color.primary')}
          opacity={i === hs.length - 1 ? 1 : 0.7}
        />
      ))}
    </svg>
  )
}

function Card({
  title,
  extra,
  children,
  testid,
}: {
  title: string
  extra?: React.ReactNode
  children: React.ReactNode
  testid: string
}) {
  return (
    <div className="zk-card" data-zk={testid} style={{ minWidth: 0 }}>
      <div style={{ display: 'flex', alignItems: 'baseline', gap: tokens.space[2], marginBottom: tokens.space[3] }}>
        <span style={{ fontWeight: tokens.font.weight.medium, flex: 1 }}>{title}</span>
        {extra}
      </div>
      {children}
    </div>
  )
}

/**
 * 应用使用情况（ADR-291）：活跃、卡住的审批、数据增长、助理调用、最近错误与各角色人数。
 * 只渲染 data.sections 中的部分（业务管理员看不到助理调用与错误；开发者看不到审批、数据与角色）。
 */
export function AppUsageView({ data }: { data: AppUsageOutput; app: string }) {
  const { t } = useTranslation()
  const has = (s: AppUsageOutput['sections'][number]) => data.sections.includes(s)
  const a = has('activity') ? data.activity : undefined
  const ap = has('approvals') ? data.approvals : undefined
  const as = has('assistant') ? data.assistant : undefined
  const er = has('errors') ? data.errors : undefined
  const dt = has('data') ? data.data : undefined
  const roles = has('roles') ? data.roles : undefined
  if (!hasAnyUsage(data)) {
    return (
      <EmptyState
        size="compact"
        illustration="start"
        title={t('appUsage.empty')}
        description={t('appUsage.emptyHint')}
      />
    )
  }
  const trend = a ? trendOf(a.active7, a.prevActive7) : undefined
  return (
    <div data-zk="app-usage" style={{ display: 'grid', gap: tokens.layout.cardGap }}>
      <div className="zk-usage-kpis">
        {a && trend && (
          <KpiCard
            title={t('appUsage.active7')}
            value={a.active7}
            suffix={t('appUsage.people')}
            delta={trend.delta}
            deltaText={trend.pct !== undefined ? `${Math.abs(trend.pct)}%` : Math.abs(trend.delta)}
            hint={t('appUsage.vsPrev')}
          />
        )}
        {a && <KpiCard title={t('appUsage.active30')} value={a.active30} suffix={t('appUsage.people')} />}
        {ap && (
          <KpiCard
            title={t('appUsage.approvalsOpen')}
            value={ap.open}
            hint={ap.overdue > 0 ? t('appUsage.overdueCount', { count: ap.overdue }) : t('appUsage.noOverdue')}
          />
        )}
        {as && (
          <KpiCard
            title={t('appUsage.assistantCalls')}
            value={as.calls30}
            hint={t('appUsage.failureRate', { rate: failurePct(as.failureRate), users: as.users30 })}
          />
        )}
      </div>
      {a && (
        <Card
          title={t('appUsage.dailyActive')}
          testid="usage-daily"
          extra={<Typography.Text type="secondary">{t('appUsage.last30')}</Typography.Text>}
        >
          <MiniBars
            values={a.daily.map((d) => d.users)}
            label={t('appUsage.dailyActiveLabel', { max: Math.max(0, ...a.daily.map((d) => d.users)) })}
          />
        </Card>
      )}
      <div className="zk-grid">
        {ap && (
          <Card title={t('appUsage.stuck')} testid="usage-approvals">
            {ap.oldest.length === 0 ? (
              <Typography.Text type="secondary">{t('appUsage.noApprovals')}</Typography.Text>
            ) : (
              <List
                size="small"
                dataSource={ap.oldest}
                renderItem={(x) => (
                  <List.Item style={{ paddingInline: 0 }}>
                    <List.Item.Meta
                      title={
                        <span>
                          {x.title} {x.overdue && <StatusTag tone="error">{t('appUsage.overdue')}</StatusTag>}
                        </span>
                      }
                      description={
                        <span>
                          {t('appUsage.waitingOn', { name: x.assignee || t('appUsage.unknownAssignee') })} ·{' '}
                          {t('appUsage.since')} <TimeText value={x.since} relative />
                        </span>
                      }
                    />
                  </List.Item>
                )}
              />
            )}
          </Card>
        )}
        {dt && (
          <Card
            title={t('appUsage.dataGrowth')}
            testid="usage-data"
            extra={<Typography.Text type="secondary">{t('appUsage.new30', { count: dt.new30 })}</Typography.Text>}
          >
            {dt.objects.length === 0 ? (
              <Typography.Text type="secondary">{t('appUsage.noData')}</Typography.Text>
            ) : (
              <Table
                size="small"
                pagination={false}
                rowKey="name"
                dataSource={dt.objects}
                columns={[
                  { key: 'title', title: t('appUsage.object'), dataIndex: 'title' },
                  {
                    key: 'total',
                    title: t('appUsage.total'),
                    dataIndex: 'total',
                    align: 'right',
                    className: 'zk-tabular',
                  },
                  {
                    key: 'new7',
                    title: t('appUsage.new7Col'),
                    dataIndex: 'new7',
                    align: 'right',
                    className: 'zk-tabular',
                  },
                  {
                    key: 'trend',
                    title: t('appUsage.trend30'),
                    width: 110,
                    render: (_, o) => (
                      <MiniBars
                        values={o.daily.map((d) => d.count)}
                        label={t('appUsage.objectTrendLabel', { title: o.title, count: o.new30 })}
                      />
                    ),
                  },
                ]}
              />
            )}
          </Card>
        )}
        {er && (
          <Card
            title={t('appUsage.errors')}
            testid="usage-errors"
            extra={<Typography.Text type="secondary">{t('appUsage.last7')}</Typography.Text>}
          >
            {er.items.length === 0 ? (
              <Typography.Text type="secondary">{t('appUsage.noErrors')}</Typography.Text>
            ) : (
              <List
                size="small"
                dataSource={er.items}
                renderItem={(x) => (
                  <List.Item
                    style={{ paddingInline: 0 }}
                    extra={<span className="zk-tabular">{t('appUsage.times', { count: x.count })}</span>}
                  >
                    <List.Item.Meta
                      title={
                        <span>
                          {x.title}{' '}
                          <StatusTag tone={x.kind === 'system' ? 'error' : 'warning'}>
                            {t(x.kind === 'system' ? 'appUsage.kindSystem' : 'appUsage.kindUser')}
                          </StatusTag>
                        </span>
                      }
                      description={
                        <span>
                          {t(`appUsage.code.${x.code}`, { defaultValue: x.code })} · {t('appUsage.lastAt')}{' '}
                          <TimeText value={x.lastAt} relative />
                        </span>
                      }
                    />
                  </List.Item>
                )}
              />
            )}
          </Card>
        )}
        {roles && (
          <Card
            title={t('appUsage.roles')}
            testid="usage-roles"
            extra={<Typography.Text type="secondary">{t('appUsage.rolesHint')}</Typography.Text>}
          >
            <List
              size="small"
              dataSource={roles}
              renderItem={(r) => (
                <List.Item
                  style={{ paddingInline: 0 }}
                  extra={<span className="zk-tabular">{t('appUsage.peopleCount', { count: r.members })}</span>}
                >
                  <span style={{ color: r.level === 'business' ? undefined : cssVar('color.textSecondary') }}>
                    {r.title}
                  </span>
                </List.Item>
              )}
            />
          </Card>
        )}
      </div>
    </div>
  )
}

/** 拉取并显示使用情况（platform.app.usage）；应用未上线时只提示。 */
export function AppUsagePanel({ app, launched }: { app: string; launched: boolean }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: appUsageKey(app),
    enabled: launched,
    retry: false,
    staleTime: 60_000,
    queryFn: ({ signal }) => client.call<AppUsageOutput>('platform.app.usage', { app }, { signal }),
  })
  if (!launched) return <Typography.Text type="secondary">{t('appUsage.notLaunched')}</Typography.Text>
  if (q.error) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  if (!q.data) return <Skeleton active paragraph={{ rows: 4 }} />
  return <AppUsageView data={q.data} app={app} />
}

/** /studio/:app/usage：使用情况页（业务管理员的 "应用设置" 外壳中的入口，负责人 / 开发者也可直接打开）。 */
export function UsagePage() {
  const { t } = useTranslation()
  const { app = '' } = useParams()
  const info = useAppInfo(app)
  return (
    <div data-page="studio-usage">
      <PageHeader title={t('appUsage.title')} description={t('appUsage.pageIntro')} />
      {info.data ? <AppUsagePanel app={app} launched={!!info.data.launchedAt} /> : <Skeleton active />}
    </div>
  )
}
