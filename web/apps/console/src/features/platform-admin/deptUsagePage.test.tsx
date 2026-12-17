import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { permsForRoles } from '../../test-fixtures/permissions.fixtures.ts'
import { SUSPENSIONS_KEY, summaryKey } from './aiAdminQueries.ts'
import { BILLING_ACCOUNTS_KEY } from './billingLogic.ts'
import { DeptUsagePage } from './DeptUsagePage.tsx'
import { platformMonth, reportRange, type SummaryItem, summaryArgs } from './usageReportLogic.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const NOW = Date.parse('2026-12-15T08:00:00Z')
const RANGE = reportRange('month', NOW)

afterEach(() => vi.restoreAllMocks())

const si = (key: string, cost: number): SummaryItem => ({
  key,
  calls: 5,
  inputTokens: 10,
  outputTokens: 5,
  cacheReadTokens: 0,
  cost,
  currency: 'CNY',
})
const out = (items: SummaryItem[], groupBy: string) => ({
  groupBy,
  items,
  totals: {
    calls: 5 * items.length,
    inputTokens: 0,
    outputTokens: 0,
    cacheReadTokens: 0,
    costs: [{ currency: 'CNY', cost: items.reduce((s, i) => s + i.cost, 0) }],
  },
  truncated: false,
})

async function render(path: string, roles = ['platform_admin'], budget = 100) {
  vi.spyOn(Date, 'now').mockReturnValue(NOW)
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false, staleTime: Infinity } } })
  qc.setQueryData(['platform.org.tree', 'members'], {
    departments: [
      {
        id: 'd1',
        name: '法务部',
        members: [
          { id: 'u-1', username: 'a', displayName: '张三' },
          { id: 'u-2', username: 'b', displayName: '李四' },
          { id: 'u-3', username: 'c', displayName: '王五' },
        ],
      },
    ],
  })
  qc.setQueryData(['platform.user.me'], { id: 'me-1', platformRoles: roles })
  qc.setQueryData(PERMISSIONS_QUERY_KEY, permsForRoles(roles, { orgScope: [] }))
  qc.setQueryData(SUSPENSIONS_KEY, { items: [] })
  qc.setQueryData(BILLING_ACCOUNTS_KEY, {
    items: [
      {
        id: 'a1',
        ownerType: 'department',
        ownerId: 'd1',
        period: `${platformMonth(NOW)}-01`,
        budget,
        used: 80,
        carryOver: 0,
        updatedAt: '',
      },
    ],
  })
  const f = (group: 'user' | 'model' | 'app') => ({ range: 'month' as const, group, departmentId: 'd1' })
  qc.setQueryData(
    summaryKey(summaryArgs(f('user'), RANGE, 'user', 200)),
    out([si('u-1', 70), si('u-2', 6), si('u-3', 4)], 'user'),
  )
  qc.setQueryData(summaryKey(summaryArgs(f('model'), RANGE, 'model', 20)), out([si('deepseek-v4', 80)], 'model'))
  qc.setQueryData(summaryKey(summaryArgs(f('app'), RANGE, 'app', 20)), out([si('', 30), si('crm', 50)], 'app'))
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <DeptUsagePage />
      </RendererProvider>
    </QueryClientProvider>,
    'zh-CN',
    path,
  )
}

describe('/admin/models/usage?dept= 部门用量（ADR-210）', () => {
  it('预算执行、超支预计、成员排行（异常标红）、按模型 / 应用拆分', async () => {
    const html = await render('/admin/models/usage?dept=d1')
    expect(html).toContain('data-dept="d1"')
    expect(html).toContain('法务部 · 预算执行')
    expect(html).toContain('¥80.00')
    expect(html).toMatch(/\/ (<!-- -->)?¥100\.00/)
    // 15 日已用 80，按速度月底 ≈ 165 > 100
    expect(html).toContain('按目前速度，月底会超出预算')
    expect(html).toContain('data-anomaly="true"')
    expect(html).toContain('deepseek-v4')
    expect(html).toContain('不属于应用')
    expect(html).toContain('href="/admin/models/billing?tab=usage&amp;dept=d1"')
  })

  it('没有选择部门（平台管理员）：提示选择，不留空白', async () => {
    const html = await render('/admin/models/usage')
    expect(html).toContain('选择一个部门查看用量')
  })

  it('普通用户直访：无权限', async () => {
    const html = await render('/admin/models/usage?dept=d1', [])
    expect(html).toContain('data-zk="dept-usage-no-access"')
  })
})
