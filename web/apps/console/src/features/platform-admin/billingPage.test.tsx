import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { APPS_QUERY_KEY } from '../../shared/apps.ts'
import { renderHtml } from '../../shared/testing.tsx'
import type { UsageItem } from '../../shared/usageLogic.ts'
import { permsForRoles } from '../../test-fixtures/permissions.fixtures.ts'
import { BILLING_DEFAULTS_KEY, SUSPENSIONS_KEY, summaryKey } from './aiAdminQueries.ts'
import { BillingPage } from './BillingPage.tsx'
import { BILLING_ACCOUNTS_KEY, BILLING_PRICES_KEY, type BillingAccount, type BillingPrice } from './billingLogic.ts'
import { READINESS_KEY, type ReadinessOutput } from './readinessLogic.ts'
import {
  parseUsageFilter,
  platformMonth,
  reportRange,
  type SummaryItem,
  type SummaryOutput,
  summaryArgs,
} from './usageReportLogic.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const ORG = {
  departments: [
    {
      id: 'd1',
      name: '法务部',
      parentId: null,
      status: 'active',
      members: [
        { id: 'u-1', username: 'zhangsan', displayName: '张三' },
        { id: 'u-3', username: 'wangwu', displayName: '王五' },
        { id: 'me-1', username: 'admin', displayName: '管理员' },
      ],
      children: [],
    },
    {
      id: 'd2',
      name: '研发部',
      parentId: null,
      status: 'active',
      members: [
        { id: 'u-2', username: 'lisi', displayName: '李四' },
        { id: 'u-4', username: 'zhaoliu', displayName: '赵六' },
      ],
      children: [],
    },
  ],
}

const NOW = Date.parse('2026-12-15T08:00:00Z')
const MONTH = platformMonth(NOW)
const RANGE = reportRange('month', NOW)

afterEach(() => {
  vi.restoreAllMocks()
})

const acc = (over: Partial<BillingAccount> = {}): BillingAccount => ({
  id: 'acc-1',
  ownerType: 'department',
  ownerId: 'd1',
  period: `${MONTH}-01`,
  budget: 40,
  used: 20,
  carryOver: 0,
  updatedAt: '2026-12-15T07:00:00Z',
  ...over,
})

const price = (over: Partial<BillingPrice> = {}): BillingPrice => ({
  modelId: 'deepseek-v4',
  inputPerMtok: 2,
  outputPerMtok: 8,
  cacheReadPerMtok: 0.0015,
  currency: 'CNY',
  effectiveFrom: '2026-12-01T00:00:00Z',
  effectiveTo: null,
  ...over,
})

const usage = (over: Partial<UsageItem> = {}): UsageItem => ({
  id: 1,
  at: '2026-12-14T08:00:00Z',
  userId: 'u-1',
  departmentId: 'd1',
  app: 'crm',
  purpose: 'personal',
  modelId: 'deepseek-v4',
  inputTokens: 1200,
  outputTokens: 340,
  cacheReadTokens: 0,
  cost: 0.0312,
  currency: 'CNY',
  ...over,
})

const sitem = (key: string, cost: number, calls = 10): SummaryItem => ({
  key,
  calls,
  inputTokens: 1000 * calls,
  outputTokens: 200 * calls,
  cacheReadTokens: 0,
  cost,
  currency: 'CNY',
})

const summary = (items: SummaryItem[], groupBy: SummaryOutput['groupBy'] = 'user'): SummaryOutput => ({
  groupBy,
  items,
  totals: {
    calls: items.reduce((s, i) => s + i.calls, 0),
    inputTokens: items.reduce((s, i) => s + i.inputTokens, 0),
    outputTokens: items.reduce((s, i) => s + i.outputTokens, 0),
    cacheReadTokens: 0,
    costs: [{ currency: 'CNY', cost: items.reduce((s, i) => s + i.cost, 0) }],
  },
  truncated: false,
})

const readiness = (mode: ReadinessOutput['billingMode'] = 'metering'): ReadinessOutput => ({
  ready: true,
  billingMode: mode,
  items: [
    { key: 'price', status: 'warn', blocking: false, facts: { missingModels: ['qwen-max'] } },
    { key: 'budget', status: 'info', blocking: false, facts: { orgAvailable: 0 } },
  ],
})

const MEMBERS = [sitem('u-1', 12000.5, 300), sitem('u-2', 120, 40), sitem('u-3', 100, 30), sitem('u-4', 80, 20)]

async function renderPage(
  opts: {
    path?: string
    roles?: string[]
    adminScope?: Array<{ id: string; name: string }>
    accounts?: BillingAccount[]
    prices?: BillingPrice[]
    members?: SummaryItem[]
    detail?: UsageItem[]
    mode?: ReadinessOutput['billingMode']
    suspended?: string[]
    lng?: string
  } = {},
) {
  vi.spyOn(Date, 'now').mockReturnValue(NOW)
  const path = opts.path ?? '/admin/models/billing'
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false, staleTime: Infinity } } })
  qc.setQueryData(['platform.org.tree', false], ORG)
  qc.setQueryData(['platform.org.tree', 'members'], ORG)
  qc.setQueryData(['platform.user.me'], {
    id: 'me-1',
    username: 'admin',
    displayName: '管理员',
    email: null,
    phone: null,
    status: 'active',
    locale: 'zh-CN',
    timezone: 'Asia/Shanghai',
    managerId: null,
    isService: false,
    departments: [],
    createdAt: '',
    updatedAt: '',
    lastLoginAt: null,
    platformRoles: opts.roles ?? ['platform_admin'],
    ...(opts.adminScope ? { adminScope: opts.adminScope } : {}),
  })
  qc.setQueryData(
    PERMISSIONS_QUERY_KEY,
    permsForRoles(opts.roles ?? ['platform_admin'], { orgScope: opts.adminScope ?? [] }),
  )
  qc.setQueryData(APPS_QUERY_KEY, [{ key: 'crm', name: '客户关系管理', status: 'active' }])
  qc.setQueryData(BILLING_ACCOUNTS_KEY, { items: opts.accounts ?? [] })
  qc.setQueryData(BILLING_PRICES_KEY, { items: opts.prices ?? [] })
  qc.setQueryData(READINESS_KEY, readiness(opts.mode))
  qc.setQueryData(BILLING_DEFAULTS_KEY, { settings: { 'billing.default_user_budget': 200 } })
  qc.setQueryData(SUSPENSIONS_KEY, {
    items: (opts.suspended ?? []).map((userId) => ({ userId, at: '2026-12-10T00:00:00Z' })),
  })
  const members = opts.members ?? MEMBERS
  qc.setQueryData(summaryKey(summaryArgs({ range: 'month', group: 'user' }, RANGE, 'user', 500)), summary(members))
  // 用量页签：按 URL 筛选的聚合（合计）与明细
  const filter = parseUsageFilter(new URL(path, 'http://x').searchParams)
  const groupBy = filter.group === 'detail' ? 'user' : filter.group
  qc.setQueryData(summaryKey(summaryArgs(filter, RANGE, groupBy, 200)), summary(members, groupBy))
  qc.setQueryData(['platform.billing.usage.query', 'admin', filter, RANGE], {
    pages: [{ items: opts.detail ?? [usage()] }],
    pageParams: [undefined],
  })
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <BillingPage />
      </RendererProvider>
    </QueryClientProvider>,
    opts.lng ?? 'zh-CN',
    path,
  )
}

const near = (html: string, zk: string, text: string) =>
  new RegExp(`data-zk="${zk}"[^>]*>[\\s\\S]*?${text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`).test(html)

describe('/admin/models/billing 概览（ADR-210：信息分层，不先给流水账）', () => {
  it('计费关闭：常驻「当前只记录用量，不拦截」+ 开启入口；四张数字卡千分位两位小数；不铺明细与价目', async () => {
    const html = await renderPage({
      accounts: [
        acc({ id: 'a-org', ownerType: 'org', ownerId: 'org-1', budget: 50000, used: 12300.5, carryOver: 0 }),
        acc({ id: 'a-d1', ownerType: 'department', ownerId: 'd1', budget: 40, used: 35 }),
        acc({ id: 'a-d2', ownerType: 'department', ownerId: 'd2', budget: 30, used: 30 }),
      ],
    })
    expect(html).toContain('data-tab="overview"')
    expect(html).toContain('data-mode="metering"')
    expect(html).toContain('当前只记录用量，不拦截')
    expect(html).toContain('data-action="billing-enable"')
    // 本月花费 = 12000.5 + 120 + 100 + 80
    expect(near(html, 'billing-kpi-spent', '¥12,300.50')).toBe(true)
    expect(near(html, 'billing-kpi-users', '4')).toBe(true)
    expect(near(html, 'billing-kpi-available', '¥37,699.50')).toBe(true)
    expect(html).toContain('只计量')
    // 预计月底存在且为金额格式
    expect(html).toMatch(/data-zk="billing-kpi-forecast">¥[\d,]+\.\d{2}</)
    // 需要处理：部门接近 / 用尽、异常成员、缺价目
    expect(html).toContain('法务部 已用 88% 预算')
    expect(html).toContain('研发部 本月预算已用尽')
    expect(html).toContain('张三 本月花费 ¥12,000.50，远高于其他成员')
    expect(html).toContain('qwen-max 还没有价目')
    // 部门预算行可点进部门用量；成员排行异常标红、点名进入明细
    expect(html).toContain('href="/admin/models/usage?dept=d1"')
    expect(html).toContain('data-anomaly="true"')
    expect(html).toContain('href="/admin/models/billing?tab=usage&amp;user=u-1"')
    // 首屏不铺明细表、价目表与账户表
    expect(html).not.toContain('data-zk="billing-usage"')
    expect(html).not.toContain('data-zk="billing-prices"')
    expect(html).not.toContain('data-zk="billing-accounts"')
  })

  it('计费开启：横幅改为「计费已开启」+ 关闭入口；可用额度不再标「只计量」', async () => {
    const html = await renderPage({
      mode: 'enforcing',
      accounts: [acc({ id: 'a-org', ownerType: 'org', ownerId: 'org-1', budget: 1000, used: 100 })],
    })
    expect(html).toContain('data-mode="enforcing"')
    expect(html).toContain('计费已开启')
    expect(html).toContain('data-action="billing-disable"')
    expect(html).not.toContain('只计量')
    expect(html).toContain('本月额度 ¥1,000.00')
  })

  it('已暂停的员工在排行中标注', async () => {
    const html = await renderPage({ suspended: ['u-2'] })
    expect(html).toContain('已暂停')
  })
})

describe('/admin/models/billing 用量页签（ADR-210/211）', () => {
  it('深链 ?tab=usage&user=u-1：明细含员工与部门列，金额统一两位小数，合计来自聚合', async () => {
    const html = await renderPage({
      path: '/admin/models/billing?tab=usage&user=u-1',
      detail: [usage(), usage({ id: 2, cost: 0.082, userId: 'u-2', departmentId: 'd2', app: '', estimated: true })],
    })
    expect(html).toContain('data-tab="usage"')
    expect(html).toContain('data-zk="billing-usage-filters"')
    expect(near(html, 'usage-user', '张三')).toBe(true)
    expect(near(html, 'usage-dept', '法务部')).toBe(true)
    expect(near(html, 'usage-dept', '研发部')).toBe(true)
    expect(near(html, 'usage-cost', '¥0.03')).toBe(true)
    expect(near(html, 'usage-cost', '¥0.08')).toBe(true)
    expect(html).not.toContain('¥0.0312')
    // 估算用量（提供方未返回用量，按字节估算，ADR-197）标「估算」，只标一条
    expect((html.match(/data-zk="usage-estimated"/g) ?? []).length).toBe(1)
    expect(near(html, 'billing-usage-cost', '¥12,300.50')).toBe(true)
    // 个人助理用途可点进任务；平台管理员可按当前筛选导出
    expect(html).toContain('data-action="billing-export"')
  })

  it('应用筛选是按名称搜索的选择器（不再手填应用标识）；按应用聚合显示应用名称（ADR-218）', async () => {
    const html = await renderPage({
      path: '/admin/models/billing?tab=usage&group=app&app=crm',
      members: [sitem('crm', 1.5)],
    })
    expect(html).toContain('data-zk="billing-app-filter"')
    expect(html).not.toContain('placeholder="应用标识"')
    expect(near(html, 'billing-app-filter', '客户关系管理')).toBe(true)
    expect(near(html, 'summary-key', '客户关系管理')).toBe(true)
  })

  it('?group=user：按员工聚合表，员工名可点进明细', async () => {
    const html = await renderPage({ path: '/admin/models/billing?tab=usage&group=user' })
    expect(html).toContain('data-zk="billing-usage-summary"')
    expect(html).toContain('张三')
    expect(near(html, 'summary-cost', '¥12,000.50')).toBe(true)
  })
})

describe('/admin/models/billing 预算与价目页签', () => {
  it('预算页签：部门预算行（两行布局）与账户表；金额千分位', async () => {
    const html = await renderPage({
      path: '/admin/models/billing?tab=budgets',
      accounts: [
        acc({ id: 'a-org', ownerType: 'org', ownerId: 'org-1', budget: 50000, used: 0 }),
        acc({ id: 'a-d1', ownerType: 'department', ownerId: 'd1', budget: 40, used: 35 }),
      ],
    })
    expect(html).toContain('data-zk="billing-departments-all"')
    expect(near(html, 'billing-dept-amount', '¥35.00 / ¥40.00')).toBe(true)
    expect(html).toContain('data-zk="billing-accounts"')
    expect(html).toContain('¥50,000.00')
    expect(html).toContain('data-action="billing-new-budget"')
    // 默认额度（billing.default_user_budget / default_department_budget）：新员工 / 新部门按需开通时使用
    expect(html).toContain('data-zk="billing-defaults"')
    expect(near(html, 'billing-default-user', '¥200.00')).toBe(true)
    expect(near(html, 'billing-default-department', '不限')).toBe(true)
    expect(html).toContain('data-action="billing-defaults-edit"')
  })

  it('预算页签：组织未设预算时有「设置组织预算」入口（开启计费前检查「去处理」跳到这里），只计量时也能设', async () => {
    const html = await renderPage({
      path: '/admin/models/billing?tab=budgets',
      accounts: [acc({ id: 'a-d1', ownerType: 'department', ownerId: 'd1', budget: 40, used: 35 })],
    })
    expect(html).toContain('data-mode="metering"')
    expect(html).toContain('data-zk="billing-org-budget-card"')
    expect(near(html, 'billing-org-budget-card', '本月组织账户尚未开启')).toBe(true)
    expect(near(html, 'billing-org-budget-card', 'data-action="billing-org-budget"')).toBe(true)
  })

  it('预算页签：组织已有预算时显示可用额度，仍可修改', async () => {
    const html = await renderPage({
      path: '/admin/models/billing?tab=budgets',
      accounts: [acc({ id: 'a-org', ownerType: 'org', ownerId: 'org-1', budget: 50000, used: 100 })],
    })
    expect(near(html, 'billing-org-budget-card', '¥49,900.00')).toBe(true)
    expect(near(html, 'billing-org-budget-card', 'data-action="billing-org-budget"')).toBe(true)
  })

  it('价目页签：单价最多 4 位小数', async () => {
    const html = await renderPage({ path: '/admin/models/billing?tab=prices', prices: [price()] })
    expect(html).toContain('data-zk="billing-prices"')
    expect(html).toContain('¥2.00')
    expect(html).toContain('¥0.0015')
  })
})

describe('/admin/models/billing 角色', () => {
  it('org_admin：无计费模式横幅、无价目页签、无导出；有范围提示', async () => {
    const html = await renderPage({
      roles: ['org_admin'],
      adminScope: [{ id: 'd1', name: '法务部' }],
      path: '/admin/models/billing?tab=usage',
    })
    expect(html).toContain('data-zk="billing-org-hint"')
    expect(html).not.toContain('data-zk="billing-mode"')
    expect(html).not.toContain('data-action="billing-export"')
    expect(html).not.toContain('>价目<')
  })

  it('普通用户直访：无权限，不渲染计费内容', async () => {
    const html = await renderPage({ roles: [] })
    expect(html).toContain('data-zk="billing-no-access"')
    expect(html).not.toContain('data-zk="billing-overview"')
  })
})
