// 仪表盘（第 12.3.2 节、第 12.10 节）：标题下写明统计范围（视图过滤条件，例如不含已报废），栅格整行铺满不留右侧空白；
// 移动端（第 12.6 节）：仪表盘直达链接给出 "打开桌面版"（不是死路）；看板视图按分组字段分段显示，每段带记录数。
import type { Page } from '@playwright/test'
import type { Args, MockBackend } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const count = { metrics: [{ fn: 'count', as: 'n' }] }
const views = {
  pipeline_stats: {
    title: '商机统计',
    spec: {
      object: 'opportunity',
      type: 'dashboard',
      filter: { field: 'stage', op: 'ne', value: 'lost' },
      dashboard: {
        widgets: [
          { type: 'metric', title: '商机数', aggregate: count },
          {
            type: 'metric',
            title: '谈判中',
            aggregate: { ...count, filter: { field: 'stage', op: 'eq', value: 'negotiating' } },
          },
          {
            type: 'metric',
            title: '已赢单',
            aggregate: { ...count, filter: { field: 'stage', op: 'eq', value: 'won' } },
          },
          { type: 'bar', title: '各阶段商机', aggregate: { ...count, groupBy: ['stage'] } },
          { type: 'pie', title: '阶段分布', aggregate: { ...count, groupBy: ['stage'] } },
          {
            type: 'line',
            title: '按月新增',
            aggregate: { ...count, groupBy: [{ field: 'won_date', trunc: 'month' }] },
          },
        ],
      },
    },
  },
  board: {
    title: '商机看板',
    spec: { object: 'opportunity', type: 'kanban', kanban: { groupBy: 'stage', card: ['name'] } },
  },
}

/** 在场景的 manifest 上加两个视图；查询按 filter 中的 stage 条件过滤，aggregate 按阶段计数。 */
function withViews(backend: MockBackend, crm: CrmScenario) {
  backend.on('crm.ui.manifest', (_a, ctx) => {
    const m = crm.manifest(ctx.user) as Record<string, unknown>
    return { ...m, etag: '"views"', views: { ...(m.views as object), ...views } }
  })
  const stageOf = (f: unknown): string | undefined => {
    if (!f || typeof f !== 'object') return undefined
    const n = f as { field?: string; op?: string; value?: unknown; and?: unknown[] }
    if (n.and) return n.and.map(stageOf).find((x) => x !== undefined)
    return n.field === 'stage' && n.op === 'eq' ? String(n.value) : undefined
  }
  const rows = (a: Args) => {
    const s = stageOf(a.filter)
    return [...crm.table('opportunity').values()].filter((r) => s === undefined || r.stage === s)
  }
  backend.on('crm.opportunity.query', (a) => ({ items: rows(a), hasMore: false, nextCursor: null }))
  backend.on('crm.opportunity.aggregate', (a) => {
    const g = (a.groupBy as unknown[] | undefined)?.[0]
    const all = rows(a)
    if (g !== 'stage') return { items: [{ n: all.length }] }
    const by = new Map<string, number>()
    for (const r of all) by.set(String(r.stage), (by.get(String(r.stage)) ?? 0) + 1)
    return { items: [...by].map(([stage, n]) => ({ stage, n })) }
  })
}

async function rightGap(page: Page): Promise<number[]> {
  return page.evaluate(() => {
    const row = document.querySelector('main .ant-row')
    if (!row) return [Number.NaN]
    const right = row.getBoundingClientRect().right
    // 每一行最右侧卡片与栅格右边缘的距离
    const tops = new Map<number, number>()
    for (const col of row.querySelectorAll(':scope > .ant-col')) {
      const b = col.getBoundingClientRect()
      const top = Math.round(b.top)
      tops.set(top, Math.max(tops.get(top) ?? 0, b.right))
    }
    return [...tops.values()].map((r) => Math.round(right - r))
  })
}

test('仪表盘：标题下说明统计范围，栅格每行铺满 @mock', async ({ page, backend, crm, loginAs }) => {
  withViews(backend, crm)
  await loginAs('admin')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/a/crm/views/pipeline_stats')
  await expect(page.locator('[data-zk="page-header"] h1')).toHaveText('商机统计')
  await expect(page.locator('[data-dashboard-scope]')).toHaveText('统计范围：阶段 不等于 输单')
  await expect(page.locator('[data-widget="line"]')).toBeVisible()
  for (const gap of await rightGap(page)) expect(gap).toBeLessThanOrEqual(1)
  await expect(page.getByText('暂无数据')).toHaveCount(0)
})

test('移动端：仪表盘直达链接给出 "打开桌面版"；看板按阶段分段并显示记录数 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  withViews(backend, crm)
  await loginAs('admin')
  await page.setViewportSize({ width: 390, height: 844 })

  await page.goto('/m/a/crm/views/pipeline_stats')
  const desk = page.locator('[data-page="desktop-only"]')
  await expect(desk).toContainText('「商机统计」请在电脑上查看')
  await expect(desk.getByRole('link', { name: '打开桌面版' })).toHaveAttribute(
    'href',
    '/a/crm/views/pipeline_stats?desktop=1',
  )
  await desk.getByRole('button', { name: '回到应用首页' }).click()
  await expect(page).not.toHaveURL(/pipeline_stats/)

  await page.goto('/m/a/crm/views/board')
  const heads = page.locator('.m-kanban-head')
  await expect(heads).toHaveCount(4)
  await expect(heads.nth(0)).toContainText('线索')
  await expect(heads.nth(0)).toContainText('2 条')
  await expect(heads.nth(1)).toContainText('谈判')
  await expect(heads.nth(1)).toContainText('1 条')
  // 卡片在所属分段下
  const negotiating = page.locator('[data-group-list="negotiating"]')
  await expect(negotiating.locator('.m-card')).toHaveCount(1)
  await expect(negotiating).toContainText('甲公司扩容')
  await expect(page.locator('[data-group-list="lead"] .m-card')).toHaveCount(2)
  // 空分组默认折叠，标题只显示 "0 条"（ADR-145）
  await expect(page.locator('.m-kanban-head[data-group="won"]')).toHaveAttribute('data-empty', 'true')
  await expect(page.locator('[data-group-list="won"]')).toBeHidden()
})
