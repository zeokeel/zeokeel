import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { shortId, useApiClient, useDepartmentNames, useMe, usePermissionSet, useUserNames } from '@zeokeel/renderer'
import { ErrorState, tokens } from '@zeokeel/ui'
import { Alert, Card, Skeleton, Tabs } from 'antd'
import { useMemo, useState } from 'react'
import { useSearchParams } from 'react-router'
import { AdminScopeBanner } from './AdminScopeBanner.tsx'
import { useAdminScope } from './adminScope.ts'
import { useReadiness } from './aiAdminQueries.ts'
import { BillingModeBanner } from './BillingModeBanner.tsx'
import { BillingOverview } from './BillingOverview.tsx'
import { BillingUsageTab } from './BillingUsageTab.tsx'
import { BudgetDialog } from './billing/BudgetDialog.tsx'
import { BudgetTab } from './billing/BudgetTab.tsx'
import type { DialogState } from './billing/dialogParts.tsx'
import { FundDialog } from './billing/FundDialog.tsx'
import { PriceDialog } from './billing/PriceDialog.tsx'
import { PriceTab } from './billing/PriceTab.tsx'
import {
  BILLING_ACCOUNTS_KEY,
  BILLING_PRICES_KEY,
  type BillingAccount,
  type BillingPrice,
  type BillingRole,
  deptAccountsFor,
  fetchBillingAccounts,
  fetchBillingPrices,
  orgAccountFor,
  periodMonth,
  sortAccounts,
} from './billingLogic.ts'
import type { MemberRole } from './billingParts.tsx'
import { NoPermission } from './NoPermission.tsx'
import { READINESS_KEY } from './readinessLogic.ts'
import { billingTab, parseUsageFilter, platformMonth, type UsageFilter, usageFilterSearch } from './usageReportLogic.ts'

/**
 * /admin/billing：计费与用量（platform.billing.*，第 20.5 节）。
 * platform_admin：组织余额、部门预算执行、账户（设预算/充值/调整）、用量与对账 CSV 导出、模型价目（新增/改价）。
 * org_admin：仅所辖部门账户/用量 + 仅所辖部门预算下调；auditor：只读，按后端裁剪范围展示（见报告缺口）。
 */
export function BillingPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const me = useMe()
  const scope = useAdminScope()
  const perms = usePermissionSet()
  // 界面范围只读权限集（ADR-232、237）；路由守卫已拦住没有 admin.billing 的人，这里再兜底一次
  const role: BillingRole = perms?.billing ?? 'self'
  const meReady = perms !== undefined
  const denied = meReady && role === 'self'
  const platformAdmin = role === 'full'
  const orgAdmin = role === 'dept'
  const auditor = role === 'readonly'
  const canSetBudget = platformAdmin || orgAdmin
  const scopeDepts: ReadonlySet<string> | undefined = scope?.depts
  const [params, setParams] = useSearchParams()
  const tab = billingTab(params)
  const filter = useMemo(() => parseUsageFilter(params), [params])
  const [dialog, setDialog] = useState<DialogState>(null)
  const readiness = useReadiness(platformAdmin)
  const metering = platformAdmin && readiness.data ? readiness.data.billingMode !== 'enforcing' : false

  const month = platformMonth(Date.now())

  const accountsQ = useQuery({
    queryKey: BILLING_ACCOUNTS_KEY,
    queryFn: ({ signal }) => fetchBillingAccounts(client, { signal }),
    enabled: meReady && !denied,
  })
  // 价目表：平台管理员可读写；审计员可读（后端 forbidden 时页内降级说明）
  const pricesQ = useQuery({
    queryKey: BILLING_PRICES_KEY,
    queryFn: ({ signal }) => fetchBillingPrices(client, { signal }),
    enabled: meReady && (platformAdmin || auditor) && tab === 'prices',
  })

  const accounts = useMemo(() => sortAccounts(accountsQ.data?.items ?? []), [accountsQ.data])
  const deptAccounts = useMemo(() => deptAccountsFor(accounts, month), [accounts, month])
  const orgAccount = useMemo(() => orgAccountFor(accounts, month), [accounts, month])
  const priceForbidden = !platformAdmin && pricesQ.error instanceof ApiError && pricesQ.error.code === 'forbidden'
  const deptName = useDepartmentNames()
  const userName = useUserNames([me.data?.id, ...accounts.filter((a) => a.ownerType === 'user').map((a) => a.ownerId)])

  const accountName = (a: BillingAccount): string => {
    if (a.ownerType === 'org') return t('billing.accounts.ownerOrg')
    if (a.ownerType === 'department') return `${t('billing.accounts.ownerDepartment')} · ${deptName(a.ownerId)}`
    if (a.ownerType === 'user') return `${t('billing.accounts.ownerUser')} · ${userName(a.ownerId)}`
    return shortId(a.ownerId)
  }

  const refreshAccounts = () => {
    void qc.invalidateQueries({ queryKey: BILLING_ACCOUNTS_KEY })
    void qc.invalidateQueries({ queryKey: READINESS_KEY })
  }
  const refreshPrices = () => {
    void qc.invalidateQueries({ queryKey: BILLING_PRICES_KEY })
    void qc.invalidateQueries({ queryKey: READINESS_KEY })
  }
  const setTab = (next: string) => {
    const p = new URLSearchParams(params)
    if (next === 'overview') p.delete('tab')
    else p.set('tab', next)
    if (next !== 'prices') p.delete('model')
    setParams(p)
  }
  const setFilter = (f: UsageFilter) => setParams(usageFilterSearch(params, f))
  const meteringNotice = metering ? t('billingView.userBudget.meteringHint') : undefined

  const openBudgetOrg = () =>
    setDialog({
      kind: 'budget',
      target: { kind: 'org' },
      title: t('billing.dialog.budgetOrgTitle'),
      label: t('billing.overview.orgTitle'),
      initialBudget: orgAccount?.budget,
      notice: meteringNotice,
    })
  const openBudgetNew = () =>
    setDialog({
      kind: 'budget',
      target: { kind: 'new', ownerType: 'department' },
      title: t('billing.dialog.budgetTitle'),
      notice: meteringNotice,
    })
  const openBudgetAccount = (a: BillingAccount) =>
    setDialog({
      kind: 'budget',
      target: { kind: 'account', account: a },
      title: t('billing.dialog.budgetTitle'),
      label: accountName(a),
      initialBudget: a.budget,
      notice: meteringNotice,
    })
  const openMemberBudget = (userId: string) => {
    const existing = accounts.find(
      (a) => a.ownerType === 'user' && a.ownerId === userId && periodMonth(a.period) === month,
    )
    setDialog({
      kind: 'budget',
      target: existing ? { kind: 'account', account: existing } : { kind: 'new', ownerType: 'user', ownerId: userId },
      title: t('billingView.userBudget.title', { name: userName(userId) }),
      label: `${t('billing.accounts.ownerUser')} · ${userName(userId)}`,
      initialBudget: existing?.budget,
      notice: meteringNotice,
    })
  }
  const openFund = (mode: 'topup' | 'adjust', a: BillingAccount) =>
    setDialog({
      kind: 'fund',
      mode,
      account: a,
      title: mode === 'topup' ? t('billing.dialog.topupTitle') : t('billing.dialog.adjustTitle'),
      label: accountName(a),
    })
  const openPrice = (p: BillingPrice | null, initialModel?: string) =>
    setDialog({ kind: 'price', price: p, ...(initialModel ? { initialModel } : {}) })
  // ?tab=prices&model=xxx（从就绪清单 / 需要处理跳来）：价目页签直接打开预填的新增价目
  const presetModel = tab === 'prices' && platformAdmin ? params.get('model')?.trim() : undefined
  const [presetDone, setPresetDone] = useState<string | undefined>(undefined)
  if (presetModel && presetDone !== presetModel && dialog === null) {
    setPresetDone(presetModel)
    setDialog({ kind: 'price', price: null, initialModel: presetModel })
  }

  const alerts = (
    <>
      {orgAdmin && (
        <Alert
          type="info"
          showIcon
          data-zk="billing-org-hint"
          style={{ marginBottom: tokens.space[4] }}
          title={t('billing.role.orgAdmin')}
        />
      )}
      {auditor && (
        <Alert
          type="info"
          showIcon
          data-zk="billing-auditor-hint"
          style={{ marginBottom: tokens.space[4] }}
          title={t('billing.role.auditor')}
        />
      )}
    </>
  )

  // 角色守卫：未确认身份 → 加载；身份读取失败 → 错误重试；普通用户直访 → 无权限（不渲染管理内容）。
  if (me.isPending) {
    return (
      <div data-zk="billing-page" data-state="loading">
        <Card>
          <Skeleton active paragraph={{ rows: 5 }} />
        </Card>
      </div>
    )
  }
  if (me.isError) {
    return (
      <div data-zk="billing-page" data-state="error">
        <Card>
          <ErrorState error={me.error} onRetry={() => void me.refetch()} />
        </Card>
      </div>
    )
  }
  if (denied) {
    return (
      <div data-zk="billing-page" data-state="forbidden">
        <NoPermission pageKey="billing" zk="billing-no-access" />
      </div>
    )
  }

  const budgetsTab = (
    <BudgetTab
      platformAdmin={platformAdmin}
      metering={metering}
      accountsPending={accountsQ.isPending}
      accountsError={accountsQ.isError && !accountsQ.data ? accountsQ.error : undefined}
      onRetryAccounts={() => void accountsQ.refetch()}
      accounts={accounts}
      deptAccounts={deptAccounts}
      deptName={deptName}
      canSetBudget={canSetBudget}
      auditor={auditor}
      accountName={accountName}
      role={role}
      scopeDepts={scopeDepts}
      onNewBudget={openBudgetNew}
      orgAccount={orgAccount}
      onOrgBudget={openBudgetOrg}
      onFund={openFund}
      onBudgetAccount={openBudgetAccount}
    />
  )

  const pricesTab = (
    <PriceTab
      platformAdmin={platformAdmin}
      auditor={auditor}
      priceForbidden={priceForbidden}
      pricesPending={pricesQ.isPending}
      pricesError={pricesQ.isError && pricesQ.data === undefined ? pricesQ.error : undefined}
      prices={pricesQ.data?.items}
      onRetry={() => void pricesQ.refetch()}
      onNew={() => openPrice(null)}
      onEdit={(p) => openPrice(p)}
    />
  )

  const memberRole: MemberRole = role
  const items = [
    {
      key: 'overview',
      label: t('billingView.tabs.overview'),
      children:
        tab === 'overview' ? (
          <BillingOverview
            role={memberRole}
            orgAccount={orgAccount}
            deptAccounts={deptAccounts}
            accountsPending={accountsQ.isPending}
            onMemberBudget={openMemberBudget}
            onOrgBudget={openBudgetOrg}
          />
        ) : null,
    },
    {
      key: 'usage',
      label: t('billingView.tabs.usage'),
      children:
        tab === 'usage' ? (
          <BillingUsageTab filter={filter} onFilter={setFilter} canExport={platformAdmin} scopeDepts={scopeDepts} />
        ) : null,
    },
    { key: 'budgets', label: t('billingView.tabs.budgets'), children: tab === 'budgets' ? budgetsTab : null },
    ...(platformAdmin || auditor
      ? [{ key: 'prices', label: t('billingView.tabs.prices'), children: tab === 'prices' ? pricesTab : null }]
      : []),
  ]

  return (
    <div data-zk="billing-page" data-state="ready" data-tab={tab}>
      {alerts}
      <AdminScopeBanner />
      {platformAdmin && (
        <div style={{ marginBottom: tokens.space[4] }}>
          <BillingModeBanner enabled />
        </div>
      )}
      <Tabs data-zk="billing-tabs" activeKey={tab} onChange={setTab} items={items} />

      {dialog?.kind === 'budget' && (
        <BudgetDialog
          state={dialog}
          currentPeriod={month}
          role={role}
          scopeDepts={scopeDepts}
          onClose={() => setDialog(null)}
          onSaved={refreshAccounts}
        />
      )}
      {dialog?.kind === 'fund' && (
        <FundDialog state={dialog} onClose={() => setDialog(null)} onSaved={refreshAccounts} />
      )}
      {dialog?.kind === 'price' && (
        <PriceDialog
          key={
            dialog.price ? `${dialog.price.modelId}:${dialog.price.effectiveFrom}` : `new:${dialog.initialModel ?? ''}`
          }
          price={dialog.price}
          initialModel={dialog.initialModel}
          onClose={() => setDialog(null)}
          onSaved={refreshPrices}
        />
      )}
    </div>
  )
}
