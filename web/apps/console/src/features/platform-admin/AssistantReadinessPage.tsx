import { useQueryClient } from '@tanstack/react-query'
import { hasAbility } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, usePermissions, useUserNames } from '@zeokeel/renderer'
import {
  cssVar,
  ErrorState,
  formatCount,
  formatMoney,
  hairline,
  LinkButton,
  px,
  SectionTitle,
  StatusTag,
  tokens,
} from '@zeokeel/ui'
import { Button, Card, Skeleton, Typography } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { useDateTime } from '../../shared/datetime.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { AutoRulePolicyCard } from './AutoRulePolicyCard.tsx'
import { SUSPENSIONS_KEY, setSuspension, useReadiness, useSummary, useSuspensions } from './aiAdminQueries.ts'
import { BillingModeDialog } from './BillingModeBanner.tsx'
import { FeedbackStatsCard } from './FeedbackStatsCard.tsx'
import { NoPermission } from './NoPermission.tsx'
import { PersonaPolicyCard } from './PersonaPolicyCard.tsx'
import {
  missingModels,
  numberFact,
  READINESS_KEY,
  type ReadinessItem,
  type ReadinessOutput,
  readinessHref,
  readinessState,
  readinessSummary,
  sortReadiness,
  stringFact,
} from './readinessLogic.ts'
import { forecastMonthEnd, reportRange, summaryArgs, totalCost } from './usageReportLogic.ts'
import { WechatChannelCard } from './WechatChannelCard.tsx'

type TFn = ReturnType<typeof useTranslation>['t']

/** 每一项的业务说明（服务端只给状态与事实，文案由界面按 key 业务化）。 */
export function readinessText(t: TFn, i: ReadinessItem, mode: ReadinessOutput['billingMode']): string {
  const k = `readiness.item.${i.key}`
  switch (i.key) {
    case 'assistant_enabled':
      return t(i.status === 'ok' ? `${k}.ok` : `${k}.todo`)
    case 'model': {
      const model = stringFact(i, 'model')
      if (i.status !== 'ok') return t(`${k}.todo`)
      return model ? t(`${k}.ok`, { model }) : t(`${k}.okNoName`)
    }
    case 'price': {
      if (i.status === 'ok') return t(`${k}.ok`)
      const models = missingModels(i)
      if (models.length === 0) return t(`${k}.warnNoName`)
      return t(i.blocking ? `${k}.todo` : `${k}.warn`, { models: models.join('、') })
    }
    case 'billing':
      return t(mode === 'enforcing' ? `${k}.enforcing` : `${k}.metering`)
    case 'budget': {
      const amount = numberFact(i, 'orgAvailable')
      const money = amount === undefined ? undefined : formatMoney(amount, 'CNY')
      if (mode !== 'enforcing') return money ? t(`${k}.meteringAmount`, { amount: money }) : t(`${k}.metering`)
      return i.status === 'ok' ? t(`${k}.ok`, { amount: money ?? '—' }) : t(`${k}.todo`)
    }
    case 'runtime':
      return t(i.status === 'ok' ? `${k}.ok` : i.status === 'off' ? `${k}.off` : `${k}.warn`)
    case 'browser':
      if (i.status === 'warn') return t(`${k}.warn`, { reason: stringFact(i, 'reason') ?? '' })
      return t(i.status === 'ok' ? `${k}.ok` : `${k}.off`)
    case 'skills': {
      const n = numberFact(i, 'enabled') ?? 0
      return n > 0 ? t(`${k}.info`, { count: n }) : t(`${k}.none`)
    }
    case 'mcp':
      return t(`${k}.info`, { count: numberFact(i, 'grants') ?? 0 })
    case 'suspended': {
      const n = numberFact(i, 'count') ?? 0
      return n > 0 ? t(`${k}.info`, { count: n }) : t(`${k}.none`)
    }
    default:
      return i.key
  }
}

function ItemRow({
  item,
  mode,
  onBilling,
}: {
  item: ReadinessItem
  mode: ReadinessOutput['billingMode']
  onBilling: () => void
}) {
  const { t } = useTranslation()
  const state = readinessState(item, mode)
  const reason = stringFact(item, 'reason')
  const config = item.key === 'assistant_enabled' ? stringFact(item, 'setting') : undefined
  const known = t(`readiness.item.${item.key}.title`, { defaultValue: '' }) !== ''
  if (!known) return null
  const isBilling = item.key === 'billing'
  const required = item.blocking || ['assistant_enabled', 'model'].includes(item.key)
  return (
    <div
      data-zk="readiness-item"
      data-key={item.key}
      data-status={item.status}
      style={{
        display: 'flex',
        flexWrap: 'wrap',
        alignItems: 'flex-start',
        gap: `${px(tokens.space[2])} ${px(tokens.space[3])}`,
        padding: `${px(tokens.space[3])} 0`,
        borderTop: hairline(cssVar('color.split')),
      }}
    >
      <div style={{ flex: `1 1 ${px(260)}`, minWidth: 0 }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[2] }}>
          <Typography.Text strong>{t(`readiness.item.${item.key}.title`)}</Typography.Text>
          <StatusTag tone={state.tone} data-zk="readiness-state" data-state={state.label}>
            {t(`readiness.status.${state.label}`, { count: numberFact(item, 'count') ?? 0 })}
          </StatusTag>
          <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
            {t(required ? 'readiness.required' : 'readiness.optional')}
          </Typography.Text>
        </div>
        <div style={{ marginTop: tokens.space[1], color: cssVar('color.textSecondary') }} data-zk="readiness-text">
          {readinessText(t, item, mode)}
        </div>
        {config && item.status !== 'ok' && (
          <div style={{ marginTop: tokens.space[1], fontSize: tokens.font.size.xs }}>
            {t('readiness.item.assistant_enabled.config')}：
            <Typography.Text code copyable>
              {config}
            </Typography.Text>
          </div>
        )}
        {reason && item.status !== 'ok' && (
          <details style={{ marginTop: tokens.space[1], fontSize: tokens.font.size.xs }} data-zk="readiness-tech">
            <summary style={{ cursor: 'pointer', color: cssVar('color.textTertiary') }}>
              {t('readiness.techDetail')}
            </summary>
            <Typography.Text type="secondary" style={{ whiteSpace: 'pre-wrap', fontSize: tokens.font.size.xs }}>
              {reason}
            </Typography.Text>
          </details>
        )}
      </div>
      <div>
        {isBilling && mode !== 'enforcing' ? (
          <Button data-action="readiness-enable-billing" onClick={onBilling}>
            {t('readiness.item.billing.action')}
          </Button>
        ) : (
          <LinkButton
            to={readinessHref(item)}
            data-action={`readiness-go-${item.key}`}
            type={item.blocking ? 'primary' : 'default'}
          >
            {t(isBilling ? 'readiness.item.billing.actionView' : `readiness.item.${item.key}.action`)}
          </LinkButton>
        )}
      </div>
    </div>
  )
}

function OpsSummary() {
  const { t } = useTranslation()
  const [now] = useState(() => Date.now())
  const args = summaryArgs({ range: 'month', group: 'user' }, reportRange('month', now), 'user', 500)
  const q = useSummary(args, true)
  const total = totalCost(q.data)
  const cell = (zk: string, label: string, value: string) => (
    <div data-zk={zk} style={{ minWidth: 140 }}>
      <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>{label}</div>
      <div className="zk-tabular" style={{ fontSize: tokens.font.size.lg, fontWeight: tokens.font.weight.semibold }}>
        {value}
      </div>
    </div>
  )
  return (
    <Card
      data-zk="readiness-ops"
      title={t('readiness.ops.title')}
      extra={<Link to="/admin/models/billing">{t('readiness.ops.open')}</Link>}
    >
      {q.isPending ? (
        <Skeleton active paragraph={{ rows: 1 }} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[6] }}>
          {cell('readiness-ops-spent', t('readiness.ops.spent'), formatMoney(total.cost, total.currency))}
          {cell(
            'readiness-ops-forecast',
            t('readiness.ops.forecast'),
            formatMoney(forecastMonthEnd(total.cost, now), total.currency),
          )}
          {cell(
            'readiness-ops-users',
            t('readiness.ops.users'),
            `${formatCount(q.data.items.filter((i) => i.calls > 0).length)}${q.data.truncated ? '+' : ''}`,
          )}
        </div>
      )}
    </Card>
  )
}

function SuspendedList() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const dt = useDateTime()
  const { run, message } = useAction()
  const q = useSuspensions(true)
  const items = q.data?.items ?? []
  const name = useUserNames(items.map((i) => i.userId))
  if (q.isPending || q.isError || items.length === 0) return null
  return (
    <Card data-zk="readiness-suspended" title={t('readiness.suspendedList.title')}>
      {items.map((s) => (
        <div
          key={s.userId}
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            justifyContent: 'space-between',
            alignItems: 'center',
            gap: tokens.space[2],
            padding: `${px(tokens.space[2])} 0`,
            borderTop: hairline(cssVar('color.split')),
          }}
        >
          <span>
            {name(s.userId)}
            <Typography.Text
              type="secondary"
              style={{ marginInlineStart: tokens.space[2], fontSize: tokens.font.size.xs }}
            >
              {t('readiness.suspendedList.at', { at: dt(s.at) })}
            </Typography.Text>
          </span>
          <Button
            size="small"
            data-action="readiness-resume"
            onClick={() =>
              void run(async () => {
                await setSuspension(client, s.userId, false, idem())
                void message.success(t('readiness.suspendedList.resumeDone', { name: name(s.userId) }))
                void qc.invalidateQueries({ queryKey: SUSPENSIONS_KEY })
                void qc.invalidateQueries({ queryKey: READINESS_KEY })
              })
            }
          >
            {t('readiness.suspendedList.resume')}
          </Button>
        </div>
      ))}
    </Card>
  )
}

/** /admin/assistant：AI 助理启用与概览（就绪清单 + 本月运营 + 暂停名单，ADR-209）。 */
export function AssistantReadinessPage() {
  const { t } = useTranslation()
  const me = usePermissions()
  const admin = hasAbility(me.data, 'admin.assistant')
  const q = useReadiness(admin)
  const [dialog, setDialog] = useState(false)
  const header = { title: t('readiness.title'), description: t('readiness.subtitle') }
  if (me.isPending) {
    return (
      <AdminPage {...header}>
        <Card>
          <Skeleton active paragraph={{ rows: 6 }} />
        </Card>
      </AdminPage>
    )
  }
  if (!admin) return <NoPermission pageKey="runtime" zk="readiness-no-access" descKey="readiness.noAccess" />
  const data = q.data
  const summary = data ? readinessSummary(data) : undefined
  return (
    <div data-zk="readiness-page" data-state={q.isPending ? 'loading' : q.isError ? 'error' : 'ready'}>
      <AdminPage
        {...header}
        actions={
          <Button data-action="readiness-refresh" loading={q.isFetching} onClick={() => void q.refetch()}>
            {t('readiness.refresh')}
          </Button>
        }
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
          <Card data-zk="readiness-checklist">
            {q.isPending ? (
              <Skeleton active paragraph={{ rows: 6 }} />
            ) : q.isError || !data || !summary ? (
              <ErrorState error={q.error} onRetry={() => void q.refetch()} />
            ) : (
              <>
                <div data-zk="readiness-verdict" data-ready={summary.ready ? 'true' : 'false'}>
                  <StatusTag tone={summary.ready ? 'success' : 'error'}>
                    {t(summary.ready ? 'readiness.status.ok' : 'readiness.status.todo')}
                  </StatusTag>
                  <div style={{ margin: `${px(tokens.space[2])} 0 ${px(tokens.space[1])}` }}>
                    <SectionTitle inline>
                      {summary.ready
                        ? t('readiness.verdictReady')
                        : t('readiness.verdictBlocked', { count: summary.blocking })}
                    </SectionTitle>
                  </div>
                  <Typography.Paragraph type="secondary">
                    {t(summary.ready ? 'readiness.verdictReadyHint' : 'readiness.verdictBlockedHint')}
                  </Typography.Paragraph>
                </div>
                {sortReadiness(data.items).map((i) => (
                  <ItemRow key={i.key} item={i} mode={data.billingMode} onBilling={() => setDialog(true)} />
                ))}
              </>
            )}
          </Card>
          <OpsSummary />
          <SuspendedList />
          <AutoRulePolicyCard />
          <PersonaPolicyCard />
          <WechatChannelCard />
          <FeedbackStatsCard />
        </div>
      </AdminPage>
      {dialog && <BillingModeDialog mode="enable" readiness={data} onClose={() => setDialog(false)} />}
    </div>
  )
}
