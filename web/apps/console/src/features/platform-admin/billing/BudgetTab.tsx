import { useTranslation } from '@zeokeel/i18n'
import { EmptyState, ErrorState, formatMoney, RowActions, tokens } from '@zeokeel/ui'
import { Button, Card, Skeleton, Table, Typography } from 'antd'
import { BillingDefaultsCard } from '../BillingDefaultsCard.tsx'
import {
  accountActions,
  accountBudgetState,
  type BillingAccount,
  type BillingRole,
  periodMonth,
} from '../billingLogic.ts'
import { DeptBudgetRow } from '../billingParts.tsx'

/** 预算页签：组织/部门预算与账户列表（设预算、充值、调整入口）；组织预算入口常驻，开启计费前检查的「去处理」跳到这里。 */
export function BudgetTab({
  platformAdmin,
  metering,
  accountsPending,
  accountsError,
  accounts,
  deptAccounts,
  deptName,
  canSetBudget,
  auditor,
  accountName,
  role,
  scopeDepts,
  onNewBudget,
  orgAccount,
  onOrgBudget,
  onRetryAccounts,
  onFund,
  onBudgetAccount,
}: {
  platformAdmin: boolean
  metering: boolean
  accountsPending: boolean
  accountsError?: unknown
  onRetryAccounts: () => void
  accounts: readonly BillingAccount[]
  deptAccounts: readonly BillingAccount[]
  deptName: (id: string) => string
  canSetBudget: boolean
  auditor: boolean
  accountName: (a: BillingAccount) => string
  role: BillingRole
  scopeDepts: ReadonlySet<string> | undefined
  onNewBudget: () => void
  orgAccount: BillingAccount | undefined
  onOrgBudget: () => void
  onFund: (mode: 'topup' | 'adjust', a: BillingAccount) => void
  onBudgetAccount: (a: BillingAccount) => void
}) {
  const { t } = useTranslation()
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
      {platformAdmin && (
        <Card
          data-zk="billing-org-budget-card"
          title={t('billing.overview.orgTitle')}
          extra={
            <Button data-action="billing-org-budget" onClick={onOrgBudget}>
              {t('billing.overview.orgEmptyAction')}
            </Button>
          }
        >
          {accountsPending ? (
            <Skeleton active title={false} paragraph={{ rows: 1 }} />
          ) : orgAccount ? (
            <Typography.Text className="zk-tabular" strong>
              {t('billing.overview.available')} {formatMoney(accountBudgetState(orgAccount).available, 'CNY')}
            </Typography.Text>
          ) : (
            <EmptyState
              size="inline"
              illustration="inbox"
              title={t('billing.overview.orgEmptyTitle')}
              description={t('billing.overview.orgSetHint')}
            />
          )}
        </Card>
      )}
      <BillingDefaultsCard editable={platformAdmin} metering={metering} />
      <Card data-zk="billing-departments-all" title={t('billing.budget.title')}>
        <Typography.Paragraph type="secondary" style={{ marginTop: 0, fontSize: tokens.font.size.xs }}>
          {t('billing.budget.hint')}
        </Typography.Paragraph>
        {accountsPending ? (
          <Skeleton active paragraph={{ rows: 3 }} />
        ) : deptAccounts.length === 0 ? (
          <EmptyState
            size="inline"
            illustration="inbox"
            title={t('billing.budget.emptyTitle')}
            description={t('billing.budget.emptyHint')}
          />
        ) : (
          deptAccounts.map((a) => <DeptBudgetRow key={a.id} account={a} name={deptName(a.ownerId)} />)
        )}
      </Card>
      <Card
        data-zk="billing-accounts"
        title={t('billing.accounts.title')}
        extra={
          canSetBudget ? (
            <Button data-action="billing-new-budget" onClick={onNewBudget}>
              {t('billing.accounts.newBudget')}
            </Button>
          ) : undefined
        }
      >
        {accountsPending ? (
          <Skeleton active paragraph={{ rows: 4 }} />
        ) : accountsError !== undefined ? (
          <ErrorState error={accountsError} onRetry={onRetryAccounts} />
        ) : accounts.length === 0 ? (
          <EmptyState
            illustration="inbox"
            title={
              auditor
                ? t('billing.accounts.emptyAuditor')
                : platformAdmin
                  ? t('billing.accounts.emptyTitle')
                  : t('billing.accounts.emptyDept')
            }
            description={platformAdmin ? t('billing.accounts.emptyHint') : undefined}
          />
        ) : (
          <Table<BillingAccount>
            rowKey="id"
            dataSource={accounts}
            pagination={accounts.length > 50 ? { pageSize: 50, showSizeChanger: false } : false}
            scroll={{ x: 880 }}
            columns={[
              { title: t('billing.accounts.colAccount'), key: 'account', render: (_: unknown, a) => accountName(a) },
              {
                title: t('billing.accounts.colPeriod'),
                key: 'period',
                width: 100,
                render: (_: unknown, a) => periodMonth(a.period),
              },
              ...(['budget', 'used', 'carryOver'] as const).map((k) => ({
                title: t(`billing.accounts.col${k === 'carryOver' ? 'Carry' : k === 'budget' ? 'Budget' : 'Used'}`),
                key: k,
                align: 'right' as const,
                render: (_: unknown, a: BillingAccount) => (
                  <span className="zk-tabular">{formatMoney(a[k], 'CNY')}</span>
                ),
              })),
              {
                title: t('billing.accounts.colAvailable'),
                key: 'available',
                align: 'right',
                render: (_: unknown, a) => (
                  <span className="zk-tabular">{formatMoney(accountBudgetState(a).available, 'CNY')}</span>
                ),
              },
              {
                title: t('billing.accounts.colActions'),
                key: 'actions',
                width: 180,
                render: (_: unknown, a) => {
                  const ops = accountActions(role, a, scopeDepts)
                  if (ops.length === 0) {
                    return <Typography.Text type="secondary">{t('billing.accounts.readOnly')}</Typography.Text>
                  }
                  return (
                    <RowActions
                      inline={1}
                      actions={ops.map((op) =>
                        op === 'topup'
                          ? {
                              key: 'topup',
                              label: t('billing.accounts.topup'),
                              action: 'billing-topup',
                              onClick: () => onFund('topup', a),
                            }
                          : op === 'set_budget'
                            ? {
                                key: 'set_budget',
                                label: t('billing.accounts.setBudget'),
                                action: 'billing-set-budget',
                                onClick: () => onBudgetAccount(a),
                              }
                            : {
                                key: 'adjust',
                                label: t('billing.accounts.adjust'),
                                action: 'billing-adjust',
                                onClick: () => onFund('adjust', a),
                              },
                      )}
                    />
                  )
                },
              },
            ]}
          />
        )}
      </Card>
    </div>
  )
}
