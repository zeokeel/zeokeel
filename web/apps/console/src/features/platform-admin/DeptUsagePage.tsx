import { useQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import {
  useApiClient,
  useDepartmentNames,
  useMe,
  usePermissionSet,
  useUserDepartments,
  useUserNames,
} from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, formatCount, formatMoney, px, StatusTag, tokens } from '@zeokeel/ui'
import { Card, Skeleton, Table, Typography } from 'antd'
import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { DepartmentSelect } from '../../shared/pickers.tsx'
import { useAdminScope } from './adminScope.ts'
import { useSummary, useSuspensions } from './aiAdminQueries.ts'
import {
  accountBudgetState,
  BILLING_ACCOUNTS_KEY,
  deptAccountsFor,
  fetchBillingAccounts,
  purposeKey,
} from './billingLogic.ts'
import { BudgetBar, budgetTone, MemberRanking, type MemberRole } from './billingParts.tsx'
import { NoPermission } from './NoPermission.tsx'
import {
  anomalyMembers,
  forecastMonthEnd,
  platformMonth,
  reportRange,
  type SummaryGroupBy,
  type SummaryItem,
  summaryArgs,
  totalCost,
} from './usageReportLogic.ts'

function SplitCard({
  title,
  dept,
  groupBy,
  range,
}: {
  title: string
  dept: string
  groupBy: SummaryGroupBy
  range: { from: string; to: string }
}) {
  const { t } = useTranslation()
  const q = useSummary(summaryArgs({ range: 'month', group: groupBy, departmentId: dept }, range, groupBy, 20), true)
  const label = (it: SummaryItem) =>
    groupBy === 'app'
      ? it.key || t('billingView.col.noApp')
      : groupBy === 'purpose'
        ? t(`billing.usage.purpose.${purposeKey(it.key)}`)
        : it.key
  return (
    <Card title={title} data-zk={`dept-usage-${groupBy}`}>
      {q.isPending ? (
        <Skeleton active paragraph={{ rows: 3 }} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : q.data.items.length === 0 ? (
        <EmptyState size="inline" illustration="inbox" title={t('billing.usage.emptyTitle')} />
      ) : (
        <Table<SummaryItem>
          size="small"
          rowKey={(r) => `${r.key}:${r.currency}`}
          pagination={false}
          dataSource={q.data.items}
          columns={[
            { title: title, key: 'k', render: (_: unknown, r) => label(r) },
            {
              title: t('billingView.col.calls'),
              key: 'calls',
              align: 'right',
              render: (_: unknown, r) => <span className="zk-tabular">{formatCount(r.calls)}</span>,
            },
            {
              title: t('billing.usage.col.cost'),
              key: 'cost',
              align: 'right',
              render: (_: unknown, r) => <span className="zk-tabular">{formatMoney(r.cost, r.currency)}</span>,
            },
          ]}
        />
      )}
    </Card>
  )
}

/** /admin/models/usage?dept=：部门用量（预算执行、预计月底、成员排行与异常、按模型 / 应用拆分；第 20.5.5 节）。 */
export function DeptUsagePage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const me = useMe()
  const scope = useAdminScope()
  const perms = usePermissionSet()
  // 界面范围只读权限集（ADR-232）：部门用量给 full / dept；其他人（含审计员）由路由守卫拦住，这里兜底
  const role: MemberRole = perms?.billing ?? 'self'
  const denied = perms !== undefined && role !== 'full' && role !== 'dept'
  const [params, setParams] = useSearchParams()
  const fallback = scope ? [...scope.roots][0] : undefined
  const dept = params.get('dept')?.trim() || fallback
  const [now] = useState(() => Date.now())
  const range = useMemo(() => reportRange('month', now), [now])
  const month = platformMonth(now)
  const deptName = useDepartmentNames()
  const userDept = useUserDepartments()
  const accountsQ = useQuery({
    queryKey: BILLING_ACCOUNTS_KEY,
    queryFn: ({ signal }) => fetchBillingAccounts(client, { signal }),
    enabled: me.data !== undefined && !denied && !!dept,
  })
  const membersQ = useSummary(
    summaryArgs({ range: 'month', group: 'user', departmentId: dept ?? '' }, range, 'user', 200),
    !!dept && !denied && me.data !== undefined,
  )
  const suspensions = useSuspensions(role === 'full' || role === 'dept')
  const members = membersQ.data?.items ?? []
  const userName = useUserNames(members.slice(0, 50).map((m) => m.key))
  const anomalies = useMemo(() => anomalyMembers(members), [members])
  const suspended = useMemo(() => new Set((suspensions.data?.items ?? []).map((s) => s.userId)), [suspensions.data])
  if (me.isPending) {
    return (
      <div data-zk="dept-usage-page" data-state="loading">
        <Card>
          <Skeleton active paragraph={{ rows: 5 }} />
        </Card>
      </div>
    )
  }
  if (denied) return <NoPermission pageKey="billing" zk="dept-usage-no-access" />

  const account = dept ? deptAccountsFor(accountsQ.data?.items ?? [], month).find((a) => a.ownerId === dept) : undefined
  const st = account ? accountBudgetState(account) : undefined
  const used = totalCost(membersQ.data)
  const forecast = forecastMonthEnd(used.cost, now)

  return (
    <div data-zk="dept-usage-page" data-dept={dept ?? ''}>
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[2] }}>
          <span style={{ color: cssVar('color.textSecondary') }}>{t('deptUsage.pickDept')}</span>
          <div style={{ width: tokens.control.width.lg, maxWidth: '100%' }}>
            <DepartmentSelect
              aria-label={t('deptUsage.pickDept')}
              placeholder={t('deptUsage.pickDeptPlaceholder')}
              value={dept ?? null}
              onChange={(v) => {
                if (typeof v === 'string') setParams({ dept: v })
              }}
              {...(scope ? { allowed: scope.depts } : {})}
            />
          </div>
          <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
            {t('deptUsage.includeChildren')}
          </Typography.Text>
        </div>
        {!dept ? (
          <Card>
            <EmptyState
              illustration="search"
              title={t('deptUsage.noDeptTitle')}
              description={t('deptUsage.noDeptHint')}
            />
          </Card>
        ) : (
          <>
            <Card
              data-zk="dept-usage-budget"
              title={`${deptName(dept)} · ${t('deptUsage.budgetTitle')}`}
              extra={
                <Link
                  to={`/admin/models/billing?tab=usage&dept=${encodeURIComponent(dept)}`}
                  data-action="dept-usage-all"
                >
                  {t('deptUsage.allUsage')}
                </Link>
              }
            >
              {accountsQ.isPending || membersQ.isPending ? (
                <Skeleton active paragraph={{ rows: 2 }} />
              ) : (
                <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
                  <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: tokens.space[3] }}>
                    <span
                      className="zk-tabular"
                      data-zk="dept-usage-used"
                      style={{ fontSize: tokens.font.size.xl, fontWeight: tokens.font.weight.semibold }}
                    >
                      {formatMoney(used.cost, used.currency)}
                    </span>
                    {st && account && (
                      <>
                        <span className="zk-tabular" style={{ color: cssVar('color.textSecondary') }}>
                          / {formatMoney(st.limit, 'CNY')}
                        </span>
                        <StatusTag tone={budgetTone(st.state)}>{t(`billing.budget.state.${st.state}`)}</StatusTag>
                      </>
                    )}
                  </div>
                  {st ? <BudgetBar percent={st.percent} state={st.state} /> : null}
                  <Typography.Text type="secondary" data-zk="dept-usage-forecast">
                    {st && forecast > st.limit
                      ? t('deptUsage.forecastOver', { amount: formatMoney(forecast - st.limit, used.currency) })
                      : t('deptUsage.forecast', { amount: formatMoney(forecast, used.currency) })}
                    {' · '}
                    {t('billingView.kpi.forecastHint')}
                  </Typography.Text>
                  {!account && (
                    <Typography.Text type="secondary" data-zk="dept-usage-no-budget">
                      {t('deptUsage.noBudget')}
                    </Typography.Text>
                  )}
                </div>
              )}
            </Card>
            <Card data-zk="dept-usage-members" title={t('billingView.members.title')}>
              {membersQ.isPending ? (
                <Skeleton active paragraph={{ rows: 4 }} />
              ) : membersQ.isError ? (
                <ErrorState error={membersQ.error} onRetry={() => void membersQ.refetch()} />
              ) : (
                <MemberRanking
                  items={members}
                  anomalies={anomalies}
                  suspended={suspended}
                  role={role}
                  userName={userName}
                  userDept={userDept}
                  deptName={deptName}
                />
              )}
            </Card>
            <div
              style={{
                display: 'grid',
                gridTemplateColumns: `repeat(auto-fit, minmax(min(100%, ${px(320)}), 1fr))`,
                gap: tokens.space[4],
              }}
            >
              <SplitCard title={t('deptUsage.byModel')} dept={dept} groupBy="model" range={range} />
              <SplitCard title={t('deptUsage.byApp')} dept={dept} groupBy="app" range={range} />
            </div>
          </>
        )}
      </div>
    </div>
  )
}
