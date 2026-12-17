import { useTranslation } from '@zeokeel/i18n'
import { useDepartmentNames, useUserDepartments, useUserNames } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, formatCount, formatMoney, KpiCard, px, StatusTag, tokens } from '@zeokeel/ui'
import { Button, Card, Skeleton } from 'antd'
import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { useReadiness, useSummary, useSuspensions } from './aiAdminQueries.ts'
import { accountBudgetState, type BillingAccount } from './billingLogic.ts'
import { DeptBudgetRow, MemberRanking, type MemberRole } from './billingParts.tsx'
import { missingModels } from './readinessLogic.ts'
import { anomalyMembers, forecastMonthEnd, reportRange, summaryArgs, totalCost } from './usageReportLogic.ts'

const TOP_DEPTS = 5
const TOP_MEMBERS = 10

type Attention = { key: string; tone: 'warning' | 'error'; text: string; href: string }

/** 计费页「概览」页签：四张数字卡 → 需要处理 → 部门预算前 5 → 成员排行前 10（20.6.6 旅程二）。 */
export function BillingOverview({
  role,
  orgAccount,
  deptAccounts,
  accountsPending,
  onMemberBudget,
  onOrgBudget,
}: {
  role: MemberRole
  orgAccount: BillingAccount | undefined
  deptAccounts: readonly BillingAccount[]
  accountsPending: boolean
  onMemberBudget: (userId: string) => void
  onOrgBudget: () => void
}) {
  const { t } = useTranslation()
  const platformAdmin = role === 'full'
  const [now] = useState(() => Date.now())
  const range = reportRange('month', now)
  const usersQ = useSummary(summaryArgs({ range: 'month', group: 'user' }, range, 'user', 500), true)
  const readiness = useReadiness(platformAdmin)
  const suspensions = useSuspensions(platformAdmin || role === 'dept')
  const deptName = useDepartmentNames()
  const userDept = useUserDepartments()
  const members = usersQ.data?.items ?? []
  const userName = useUserNames(members.slice(0, 50).map((m) => m.key))
  const anomalies = useMemo(() => anomalyMembers(members), [members])
  const suspended = useMemo(() => new Set((suspensions.data?.items ?? []).map((s) => s.userId)), [suspensions.data])
  const total = totalCost(usersQ.data)
  const metering = readiness.data ? readiness.data.billingMode !== 'enforcing' : false

  const attention: Attention[] = []
  for (const a of deptAccounts) {
    const st = accountBudgetState(a)
    if (st.state === 'exhausted')
      attention.push({
        key: `dept-${a.id}`,
        tone: 'error',
        text: t('billingView.attention.deptExhausted', { name: deptName(a.ownerId) }),
        href: `/admin/models/usage?dept=${encodeURIComponent(a.ownerId)}`,
      })
    else if (st.state === 'warning')
      attention.push({
        key: `dept-${a.id}`,
        tone: 'warning',
        text: t('billingView.attention.deptWarning', { name: deptName(a.ownerId), percent: st.percent }),
        href: `/admin/models/usage?dept=${encodeURIComponent(a.ownerId)}`,
      })
  }
  for (const m of members)
    if (anomalies.has(m.key))
      attention.push({
        key: `user-${m.key}`,
        tone: 'warning',
        text: t('billingView.attention.anomaly', { name: userName(m.key), amount: formatMoney(m.cost, m.currency) }),
        href: `/admin/models/billing?tab=usage&user=${encodeURIComponent(m.key)}`,
      })
  for (const model of missingModels(readiness.data?.items.find((i) => i.key === 'price')))
    attention.push({
      key: `price-${model}`,
      tone: 'warning',
      text: t('billingView.attention.missingPrice', { model }),
      href: `/admin/models/billing?tab=prices&model=${encodeURIComponent(model)}`,
    })

  const orgState = orgAccount ? accountBudgetState(orgAccount) : undefined
  const loadingUsage = usersQ.isPending
  return (
    <div data-zk="billing-overview" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
      {usersQ.isError ? (
        <Card>
          <ErrorState error={usersQ.error} onRetry={() => void usersQ.refetch()} />
        </Card>
      ) : (
        <div
          data-zk="billing-kpis"
          style={{
            display: 'grid',
            gridTemplateColumns: `repeat(auto-fit, minmax(${px(160)}, 1fr))`,
            gap: tokens.space[3],
          }}
        >
          <KpiCard
            title={t('billingView.kpi.spent')}
            loading={loadingUsage}
            value={<span data-zk="billing-kpi-spent">{formatMoney(total.cost, total.currency)}</span>}
            hint={t('billingView.kpi.calls', { count: formatCount(usersQ.data?.totals.calls ?? 0) })}
          />
          <KpiCard
            title={t('billingView.kpi.forecast')}
            loading={loadingUsage}
            value={
              <span data-zk="billing-kpi-forecast">
                {formatMoney(forecastMonthEnd(total.cost, now), total.currency)}
              </span>
            }
            hint={t('billingView.kpi.forecastHint')}
          />
          <KpiCard
            title={t('billingView.kpi.users')}
            loading={loadingUsage}
            value={
              <span data-zk="billing-kpi-users">
                {formatCount(members.filter((m) => m.key !== '' && m.calls > 0).length)}
                {usersQ.data?.truncated ? '+' : ''}
              </span>
            }
            hint={t('billingView.kpi.usersHint')}
          />
          {platformAdmin && (
            <KpiCard
              title={t('billingView.kpi.available')}
              loading={accountsPending}
              value={
                <span data-zk="billing-kpi-available">
                  {orgState ? formatMoney(orgState.available, 'CNY') : t('billingView.kpi.notSet')}
                </span>
              }
              hint={
                metering
                  ? t('billingView.kpi.meteringOnlyHint')
                  : orgAccount
                    ? t('billingView.kpi.availableOf', { amount: formatMoney(orgState?.limit ?? 0, 'CNY') })
                    : undefined
              }
              extra={
                metering ? (
                  <StatusTag tone="processing">{t('billingView.kpi.meteringOnly')}</StatusTag>
                ) : !orgAccount ? (
                  <Button size="small" type="link" data-action="billing-org-budget" onClick={onOrgBudget}>
                    {t('billing.overview.orgEmptyAction')}
                  </Button>
                ) : undefined
              }
            />
          )}
        </div>
      )}

      <Card data-zk="billing-attention" title={t('billingView.attention.title')} size="small">
        {attention.length === 0 ? (
          <div style={{ color: cssVar('color.textSecondary') }} data-zk="billing-attention-none">
            {t('billingView.attention.none')}
          </div>
        ) : (
          attention.slice(0, 8).map((a) => (
            <div
              key={a.key}
              data-zk="billing-attention-item"
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: tokens.space[2],
                padding: `${px(tokens.space[1])} 0`,
              }}
            >
              <StatusTag tone={a.tone}>
                {t(a.tone === 'error' ? 'billing.budget.state.exhausted' : 'readiness.status.warn')}
              </StatusTag>
              <span style={{ flex: 1, minWidth: 0 }}>{a.text}</span>
              <Link to={a.href}>{t('billingView.attention.view')}</Link>
            </div>
          ))
        )}
      </Card>

      <div
        style={{
          display: 'grid',
          gridTemplateColumns: `repeat(auto-fit, minmax(min(100%, ${px(360)}), 1fr))`,
          gap: tokens.space[4],
        }}
      >
        {role !== 'self' && (
          <Card
            data-zk="billing-departments"
            title={t('billingView.depts.title')}
            extra={<Link to="/admin/models/billing?tab=budgets">{t('billingView.depts.all')}</Link>}
          >
            {accountsPending ? (
              <Skeleton active paragraph={{ rows: 3 }} />
            ) : deptAccounts.length === 0 ? (
              <EmptyState size="inline" illustration="inbox" title={t('billingView.depts.empty')} />
            ) : (
              deptAccounts
                .slice(0, TOP_DEPTS)
                .map((a) => <DeptBudgetRow key={a.id} account={a} name={deptName(a.ownerId)} />)
            )}
          </Card>
        )}
        <Card
          data-zk="billing-members-card"
          title={t('billingView.members.title')}
          extra={<Link to="/admin/models/billing?tab=usage&group=user">{t('billingView.members.more')}</Link>}
        >
          {loadingUsage ? (
            <Skeleton active paragraph={{ rows: 4 }} />
          ) : (
            <MemberRanking
              items={members}
              anomalies={anomalies}
              suspended={suspended}
              role={role}
              userName={userName}
              userDept={userDept}
              deptName={deptName}
              onBudget={onMemberBudget}
              limit={TOP_MEMBERS}
            />
          )}
        </Card>
      </div>
    </div>
  )
}
