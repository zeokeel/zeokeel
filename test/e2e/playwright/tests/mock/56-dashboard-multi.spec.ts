// 跨对象仪表盘（ADR-088）：部件可指定 object；多来源部件 sources + join + computed 按部门合并预算与报销并计算执行率；
// 视图过滤只作用于与视图同一对象的来源；仪表盘内嵌交叉表；manifest 中不可读对象的部件被跳过。
import { aggregate } from '../../mock/aggregate.ts'
import type { MockBackend } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

type Manifest = { etag: string; objects: Record<string, unknown>; objectIds: Record<string, string> } & Record<
  string,
  unknown
>

const department = {
  type: 'string',
  title: '部门',
  oneOf: [
    { const: 'rd', title: '研发部' },
    { const: 'sales', title: '销售部' },
    { const: 'admin', title: '行政部' },
  ],
}
const money = (title: string) => ({ type: 'string', title, 'x-zeokeel-type': 'money', 'x-zeokeel-scale': 2 })

const objects = {
  budget: {
    id: 'obj_budget',
    title: '预算',
    titleField: 'department',
    history: false,
    schema: {
      type: 'object',
      properties: { department, year: { type: 'integer', title: '年度' }, amount: money('预算金额') },
    },
  },
  claim: {
    id: 'obj_claim',
    title: '报销单',
    titleField: 'title',
    history: false,
    schema: {
      type: 'object',
      properties: {
        title: { type: 'string', title: '事由' },
        department,
        status: { type: 'string', title: '状态', enum: ['draft', 'approved'] },
        amount: money('报销金额'),
      },
    },
  },
}

const view = {
  title: '预算驾驶舱',
  spec: {
    object: 'budget',
    type: 'dashboard',
    filter: { field: 'year', op: 'eq', value: 2026 },
    dashboard: {
      widgets: [
        { type: 'metric', title: '预算总额', aggregate: { metrics: [{ fn: 'sum', field: 'amount', as: 'v' }] } },
        {
          type: 'metric',
          title: '已批准报销',
          object: 'claim',
          aggregate: {
            filter: { field: 'status', op: 'eq', value: 'approved' },
            metrics: [{ fn: 'sum', field: 'amount', as: 'v' }],
          },
        },
        {
          type: 'metric',
          title: '机密指标',
          object: 'salary',
          aggregate: { metrics: [{ fn: 'count', as: 'n' }] },
        },
        {
          type: 'table',
          title: '预算执行率',
          sources: {
            b: {
              object: 'budget',
              aggregate: { groupBy: ['department'], metrics: [{ fn: 'sum', field: 'amount', as: 'budget' }] },
            },
            s: {
              object: 'claim',
              aggregate: {
                groupBy: ['department'],
                filter: { field: 'status', op: 'eq', value: 'approved' },
                metrics: [{ fn: 'sum', field: 'amount', as: 'spent' }],
              },
            },
          },
          join: 'department',
          computed: [{ as: 'rate', title: '执行率', expr: 'budget > 0.0 ? spent / budget : 0.0', format: 'percent' }],
        },
        {
          type: 'pivot',
          title: '报销按部门与状态',
          object: 'claim',
          pivot: {
            rows: ['department'],
            columns: ['status'],
            metrics: [{ fn: 'count', as: 'n' }],
            totals: { rows: true },
          },
        },
      ],
    },
  },
}

function install(backend: MockBackend, crm: CrmScenario) {
  const budgets = [
    { id: 'b1', department: 'rd', year: 2026, amount: '100000.00' },
    { id: 'b2', department: 'sales', year: 2026, amount: '50000.00' },
    { id: 'b0', department: 'rd', year: 2025, amount: '999999.00' },
  ]
  const claims = [
    { id: 'c1', title: '服务器', department: 'rd', status: 'approved', amount: '25000.00' },
    { id: 'c2', title: '差旅', department: 'sales', status: 'approved', amount: '10000.00' },
    { id: 'c3', title: '文具', department: 'admin', status: 'approved', amount: '500.00' },
    { id: 'c4', title: '草稿', department: 'rd', status: 'draft', amount: '1.00' },
  ]
  backend.on('crm.ui.manifest', (_a, ctx) => {
    const m = crm.manifest(ctx.user) as Manifest
    m.objects = { ...m.objects, ...structuredClone(objects) }
    for (const [name, o] of Object.entries(objects)) m.objectIds[o.id] = name
    return { ...m, etag: `${m.etag}-multi`, views: { ...(m.views as object), budget_board: view } }
  })
  backend.on('crm.budget.aggregate', (a) => aggregate(budgets, a))
  backend.on('crm.claim.aggregate', (a) => aggregate(claims, a))
}

test('跨对象仪表盘：部件 object、预算执行率（多来源 + 计算列）、内嵌交叉表，跳过不可读对象 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  install(backend, crm)
  await loginAs('admin')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/a/crm/views/budget_board')
  await expect(page.locator('[data-zk="page-header"] h1')).toHaveText('预算驾驶舱')

  const metrics = page.locator('[data-widget="metric"]')
  // salary 不在 manifest 中（不可读）：该部件不显示
  await expect(metrics).toHaveCount(2)
  await expect(page.getByText('机密指标')).toHaveCount(0)
  // 视图过滤（year = 2026）作用于预算；报销单是另一个对象，不合并
  await expect(metrics.nth(0)).toContainText('¥150,000.00')
  await expect(metrics.nth(1)).toContainText('¥35,500.00')
  for (const c of backend.callsOf('crm.claim.aggregate')) {
    expect(JSON.stringify(c.args.filter ?? null)).not.toContain('year')
  }

  const rate = page.locator('[data-widget="table"][data-sources="2"]')
  await expect(rate.locator('thead th')).toHaveText(['部门', '预算金额（合计）', '报销金额（合计）', '执行率'])
  const rows = rate.locator('tbody tr.ant-table-row')
  await expect(rows).toHaveCount(3)
  await expect(rows.nth(0).locator('td')).toHaveText(['研发部', '¥100,000.00', '¥25,000.00', '25%'])
  await expect(rows.nth(1).locator('td')).toHaveText(['销售部', '¥50,000.00', '¥10,000.00', '20%'])
  // 行政部没有预算：预算显示 —，执行率按 0 计算
  await expect(rows.nth(2).locator('td')).toHaveText(['行政部', '—', '¥500.00', '0%'])

  const pivot = page.locator('[data-widget="pivot"]')
  await expect(pivot.locator('thead th')).toHaveText(['部门', 'draft', 'approved', '合计'])
  await expect(pivot.locator('tr[data-row="研发部"] td')).toHaveText(['1', '1', '2'])
})
