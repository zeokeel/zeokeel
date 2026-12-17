// 应用站点运行时（审计修复）：看板与日历有页头与 "新建"，看板列内分页；日历有星期表头、今天高亮；
// 表格遵守 DataTable 约定（首列链接、操作列、总数）；详情页有面包屑、状态标签与按钮层级；
// 变更历史显示名称而不是 ID，新建汇总为一行；菜单项是真实链接（第 12.3.2、12.10.4 节）。
import type { MockBackend } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const views = {
  board: {
    title: '商机看板',
    spec: {
      object: 'opportunity',
      type: 'kanban',
      kanban: { groupBy: 'stage', card: ['name', 'expected_amount', 'competitors'] },
    },
  },
  cal: { title: '赢单日历', spec: { object: 'opportunity', type: 'calendar', calendar: { startField: 'won_date' } } },
}

function withViews(backend: MockBackend, crm: CrmScenario, history = false) {
  backend.on('crm.ui.manifest', (_a, ctx) => {
    const m = crm.manifest(ctx.user) as { objects: Record<string, Record<string, unknown>> } & Record<string, unknown>
    if (history) for (const o of Object.values(m.objects)) o.history = true
    return {
      ...m,
      etag: '"runtime"',
      views: { ...(m.views as object), ...views },
      navigation: {
        items: [
          { object: 'opportunity', title: '商机' },
          { view: 'board', title: '商机看板' },
        ],
      },
    }
  })
}

test('看板：页头与 "新建商机"，一列 27 张卡只先显示 20 张，空字段不显示标签 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  withViews(backend, crm)
  for (let i = 0; i < 25; i++) crm.insert('opportunity', { name: `批量商机${i}`, stage: 'lead' }, crm.users.sales1)
  await loginAs('admin')
  await page.goto('/a/crm/views/board')

  await expect(page.locator('[data-zk="page-header"] h1')).toHaveText('商机看板')
  await expect(page.locator('[data-zk="page-header"]').getByRole('button', { name: '新建商机' })).toBeVisible()
  const lead = page.locator('[data-column="lead"]')
  await expect(lead.locator('[data-column-count]')).toHaveText('27')
  await expect(lead.locator('[data-card]')).toHaveCount(20)
  await lead.getByRole('button', { name: '显示更多（还有 7 条）' }).click()
  await expect(lead.locator('[data-card]')).toHaveCount(27)
  // 竞争对手为空：卡片上不出现 "竞争对手：" 标签
  await expect(page.getByText('竞争对手：')).toHaveCount(0)
  // 页面不被一列卡片拉长
  const height = await page.evaluate(() => document.documentElement.scrollHeight)
  expect(height).toBeLessThan(2000)
})

test('日历：星期表头、日期为数字、今天高亮，有页头与新建 @mock', async ({ page, backend, crm, loginAs }) => {
  withViews(backend, crm)
  await loginAs('admin')
  await page.goto('/a/crm/views/cal')
  await expect(page.locator('[data-zk="page-header"] h1')).toHaveText('赢单日历')
  await expect(page.locator('[data-weekday]')).toHaveText(['周一', '周二', '周三', '周四', '周五', '周六', '周日'])
  await expect(page.locator('[data-today="true"]')).toHaveCount(1)
  await expect(page.locator('[data-day] >> text=/^0\\d$/')).toHaveCount(0)
})

test('列表：首列为详情链接、操作列、总数；菜单项为真实链接 @mock', async ({ page, backend, crm, loginAs }) => {
  withViews(backend, crm)
  await loginAs('admin')
  await page.goto('/a/crm/objects/opportunity')
  const link = page.locator('a[data-row-link]').first()
  await expect(link).toHaveAttribute('href', /^\/a\/crm\/objects\/opportunity\/.+/)
  await expect(page.getByRole('columnheader', { name: '操作' })).toBeVisible()
  await expect(page.locator('[data-table-total]')).toHaveText('共 3 条')
  await expect(page.locator('.ant-menu').getByRole('link', { name: '商机看板' })).toHaveAttribute(
    'href',
    '/a/crm/views/board',
  )
  // 单击菜单链接仍是单页导航
  await page.locator('.ant-menu').getByRole('link', { name: '商机看板' }).click()
  await expect(page).toHaveURL(/\/a\/crm\/views\/board$/)
})

test('详情：面包屑、状态标签、按钮层级；变更历史显示名称，新建汇总为一行 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  withViews(backend, crm, true)
  const opp = [...crm.table('opportunity').values()].find((r) => r.name === '甲公司扩容')
  const cust = [...crm.table('customer').values()].find((r) => r.name === '甲公司')
  const other = [...crm.table('customer').values()].find((r) => r.name === '乙公司')
  if (!opp || !cust || !other) throw new Error('缺少种子数据')
  const actor = crm.users.sales1
  backend.on('crm.opportunity.history', () => ({
    hasMore: false,
    items: [
      {
        id: 'h3',
        at: '2026-12-03T02:00:00Z',
        actor_id: actor.id,
        action: 'update',
        changes: { customer: [other.id, cust.id], updated_at: ['a', 'b'], row_version: [2, 3] },
      },
      {
        id: 'h2',
        at: '2026-12-02T02:00:00Z',
        actor_id: actor.id,
        action: 'transition',
        transition: 'negotiate',
        changes: { stage: ['lead', 'negotiating'] },
      },
      {
        id: 'h1',
        at: '2026-12-01T02:00:00Z',
        actor_id: actor.id,
        action: 'create',
        changes: {
          name: [null, '甲公司扩容'],
          stage: [null, 'lead'],
          owner_id: [null, actor.id],
          won_date: [null, null],
        },
      },
    ],
  }))
  await loginAs('admin')
  await page.goto(`/a/crm/objects/opportunity/${opp.id}`)

  const header = page.locator('[data-zk="page-header"]')
  await expect(header.locator('h1')).toHaveText('甲公司扩容')
  await expect(header.locator('.ant-breadcrumb').getByRole('link', { name: '商机' })).toHaveAttribute(
    'href',
    '/a/crm/objects/opportunity',
  )
  await expect(header.locator('[data-zk="status"]')).toHaveText('谈判')
  await expect(header.locator('.ant-btn-primary')).toHaveCount(1)
  await expect(header.locator('.ant-btn-primary')).toHaveAttribute('data-transition', 'win')

  const history = page.locator('[data-history-entry]')
  await expect(history).toHaveCount(3)
  await expect(page.getByText('创建了记录')).toBeVisible()
  await expect(page.getByText('— →')).toHaveCount(0)
  await expect(page.locator('[data-history-change="customer"]')).toHaveText('客户：乙公司 → 甲公司')
  await expect(page.locator('[data-history-entry="change"]').getByText('进入谈判')).toBeVisible()
  await expect(page.getByText(actor.displayName).first()).toBeVisible()
  await expect(page.getByText(actor.id.slice(0, 8))).toHaveCount(0)
  await expect(page.getByText('updated_at')).toHaveCount(0)
  await expect(page.getByText('2026/12/03 10:00')).toBeVisible()
  // 展开新建明细
  await page.getByRole('button', { name: '查看填写的 2 个字段' }).click()
  await expect(page.locator('[data-history-change="name"]')).toHaveText('商机名称：甲公司扩容')
})
