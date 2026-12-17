// 计费页与部门用量页共用的展示部件：预算条、部门预算行（375 下两行布局）、成员排行（第 20.6.6 节）。

import { useQueryClient } from '@tanstack/react-query'
import type { BillingAccess } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, formatCount, formatMoney, hairline, px, RowActions, StatusTag, tokens } from '@zeokeel/ui'
import { Typography } from 'antd'
import { Link, useNavigate } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import { SUSPENSIONS_KEY, setSuspension } from './aiAdminQueries.ts'
import { type AccountBudgetState, accountBudgetState, type BillingAccount } from './billingLogic.ts'
import { READINESS_KEY } from './readinessLogic.ts'
import type { SummaryItem } from './usageReportLogic.ts'

export function budgetTone(state: AccountBudgetState['state']): 'success' | 'warning' | 'error' | 'neutral' {
  switch (state) {
    case 'warning':
      return 'warning'
    case 'exhausted':
      return 'error'
    case 'empty':
      return 'neutral'
    default:
      return 'success'
  }
}

export function BudgetBar({ percent, state }: { percent: number; state: AccountBudgetState['state'] }) {
  const color =
    state === 'exhausted'
      ? cssVar('color.error')
      : state === 'warning'
        ? cssVar('color.warning')
        : cssVar('color.primary')
  return (
    <div
      aria-hidden="true"
      style={{
        height: px(6),
        borderRadius: tokens.radius.control,
        background: cssVar('color.split'),
        overflow: 'hidden',
      }}
    >
      <div style={{ width: `${Math.max(0, Math.min(100, percent))}%`, height: '100%', background: color }} />
    </div>
  )
}

/**
 * 部门预算行：第一行「部门名 … 百分比 状态」，第二行「进度条」，第三行「已用 / 额度 · 可用」。
 * 375 宽度下不再出现三列挤压（评审 review-frontend 第 2 节）。整行可点进入部门用量。
 */
export function DeptBudgetRow({ account, name }: { account: BillingAccount; name: string }) {
  const { t } = useTranslation()
  const st = accountBudgetState(account)
  return (
    <Link
      to={`/admin/models/usage?dept=${encodeURIComponent(account.ownerId)}`}
      data-zk="billing-dept-row"
      data-state={st.state}
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[1],
        padding: `${px(tokens.space[3])} 0`,
        borderTop: hairline(cssVar('color.split')),
        color: 'inherit',
      }}
    >
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], minWidth: 0 }}>
        <span
          style={{
            flex: '1 1 auto',
            minWidth: 0,
            overflow: 'hidden',
            textOverflow: 'ellipsis',
            whiteSpace: 'nowrap',
            color: cssVar('color.text'),
            fontWeight: tokens.font.weight.medium,
          }}
        >
          {name}
        </span>
        <span data-zk="billing-dept-percent" className="zk-tabular" style={{ color: cssVar('color.textSecondary') }}>
          {st.percent}%
        </span>
        <StatusTag tone={budgetTone(st.state)}>{t(`billing.budget.state.${st.state}`)}</StatusTag>
      </div>
      <BudgetBar percent={st.percent} state={st.state} />
      <div
        className="zk-tabular"
        style={{
          fontSize: tokens.font.size.xs,
          color: cssVar('color.textSecondary'),
          display: 'flex',
          flexWrap: 'wrap',
          gap: tokens.space[2],
        }}
      >
        <span data-zk="billing-dept-amount">
          {t('billingView.depts.usedOf', {
            used: formatMoney(account.used, 'CNY'),
            limit: formatMoney(st.limit, 'CNY'),
          })}
        </span>
        <span>
          {t('billing.budget.colAvailable')} {formatMoney(st.available, 'CNY')}
        </span>
      </div>
    </Link>
  )
}

/** 计费界面范围（platform.me.permissions.billing）。 */
export type MemberRole = BillingAccess

/** 成员排行：名次、员工（异常 / 已暂停标记）、部门、调用次数、金额；菜单：明细 / 本月额度 / 暂停或恢复 / 操作记录。 */
export function MemberRanking({
  items,
  anomalies,
  suspended,
  role,
  userName,
  userDept,
  deptName,
  onBudget,
  limit,
}: {
  items: readonly SummaryItem[]
  anomalies: ReadonlySet<string>
  suspended: ReadonlySet<string>
  role: MemberRole
  userName: (id: string) => string
  userDept: (id: string) => string | undefined
  deptName: (id: string) => string
  onBudget?: (userId: string) => void
  limit?: number
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { run, message } = useAction()
  const rows = items.filter((i) => i.key !== '').slice(0, limit ?? items.length)
  if (rows.length === 0) {
    return <EmptyState size="inline" illustration="inbox" title={t('billingView.members.empty')} />
  }
  const toggle = (userId: string, suspend: boolean) =>
    void run(async () => {
      await setSuspension(client, userId, suspend, idem())
      void message.success(
        t(suspend ? 'billingView.suspend.done' : 'billingView.suspend.resumeDone', { name: userName(userId) }),
      )
      void qc.invalidateQueries({ queryKey: SUSPENSIONS_KEY })
      void qc.invalidateQueries({ queryKey: READINESS_KEY })
    })
  return (
    <div data-zk="billing-members">
      {rows.map((m, i) => {
        const dept = userDept(m.key)
        const isSuspended = suspended.has(m.key)
        const canManage = role === 'full' || role === 'dept'
        return (
          <div
            key={`${m.key}:${m.currency}`}
            data-zk="billing-member-row"
            data-anomaly={anomalies.has(m.key) ? 'true' : 'false'}
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: tokens.space[2],
              padding: `${px(tokens.space[2])} 0`,
              borderTop: hairline(cssVar('color.split')),
            }}
          >
            <span className="zk-tabular" style={{ width: 20, color: cssVar('color.textTertiary') }}>
              {i + 1}
            </span>
            <div style={{ flex: '1 1 auto', minWidth: 0 }}>
              <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[1] }}>
                <Link
                  to={`/admin/models/billing?tab=usage&user=${encodeURIComponent(m.key)}`}
                  data-zk="billing-member-name"
                >
                  {userName(m.key)}
                </Link>
                {anomalies.has(m.key) && (
                  <span title={t('billingView.members.anomalyHint')}>
                    <StatusTag tone="error" data-zk="billing-member-anomaly">
                      {t('billingView.members.anomaly')}
                    </StatusTag>
                  </span>
                )}
                {isSuspended && <StatusTag tone="neutral">{t('billingView.members.suspended')}</StatusTag>}
              </div>
              <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
                {dept ? deptName(dept) : t('billingView.col.noDept')} ·{' '}
                {t('billingView.kpi.calls', { count: formatCount(m.calls) })}
              </Typography.Text>
            </div>
            <span
              className="zk-tabular"
              data-zk="billing-member-cost"
              style={{
                fontWeight: tokens.font.weight.medium,
                color: anomalies.has(m.key) ? cssVar('color.error') : cssVar('color.text'),
              }}
            >
              {formatMoney(m.cost, m.currency)}
            </span>
            <RowActions
              inline={0}
              actions={[
                {
                  key: 'detail',
                  label: t('billingView.members.actions.detail'),
                  action: 'member-detail',
                  onClick: () => navigate(`/admin/models/billing?tab=usage&user=${encodeURIComponent(m.key)}`),
                },
                {
                  key: 'budget',
                  label: t('billingView.members.actions.budget'),
                  action: 'member-budget',
                  hidden: role !== 'full' || !onBudget,
                  onClick: () => onBudget?.(m.key),
                },
                {
                  key: 'audit',
                  label: t('billingView.members.actions.audit'),
                  action: 'member-audit',
                  hidden: role === 'self',
                  onClick: () => navigate(`/admin/audit?userId=${encodeURIComponent(m.key)}`),
                },
                isSuspended
                  ? {
                      key: 'resume',
                      label: t('billingView.members.actions.resume'),
                      action: 'member-resume',
                      hidden: !canManage,
                      onClick: () => toggle(m.key, false),
                    }
                  : {
                      key: 'suspend',
                      label: t('billingView.members.actions.suspend'),
                      action: 'member-suspend',
                      danger: true,
                      hidden: !canManage,
                      confirm: {
                        title: t('billingView.suspend.confirmTitle', { name: userName(m.key) }),
                        description: t('billingView.suspend.confirmDesc'),
                        okText: t('billingView.suspend.confirm'),
                      },
                      onClick: () => toggle(m.key, true),
                    },
              ]}
            />
          </div>
        )
      })}
    </div>
  )
}
