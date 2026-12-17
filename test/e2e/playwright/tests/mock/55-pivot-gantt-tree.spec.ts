// 透视表、甘特图、树形视图（第 12.3.2 节，ADR-088）与移动端降级（第 12.6 节）：
// 透视表按类别 × 月份交叉汇总，合计行列另查，导出 CSV；甘特图按时间窗查询，条形、依赖线，拖动改期调用 update；
// 树形视图按层懒加载、自动展开第一层、键盘展开；移动端透视表 "请在电脑上查看"、树形逐层列表。
import { readFile } from 'node:fs/promises'
import { aggregate, matches } from '../../mock/aggregate.ts'
import type { Args, MockBackend } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

type Rec = Record<string, unknown> & { id: string; row_version: number }
type Manifest = { etag: string; objects: Record<string, unknown>; objectIds: Record<string, string> } & Record<
  string,
  unknown
>

/** 上海时区的今天 ± n 天（YYYY-MM-DD）。 */
const day = (n: number) => {
  const d = new Date(Date.now() + n * 86_400_000)
  return new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Shanghai' }).format(d)
}

const objects = {
  expense: {
    id: 'obj_expense',
    title: '报销',
    titleField: 'title',
    history: false,
    schema: {
      type: 'object',
      properties: {
        title: { type: 'string', title: '事由' },
        category: {
          type: 'string',
          title: '费用类别',
          oneOf: [
            { const: 'travel', title: '差旅' },
            { const: 'meal', title: '餐费' },
            { const: 'office', title: '办公' },
          ],
        },
        spent_on: { type: 'string', format: 'date', title: '发生日期' },
        amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money', 'x-zeokeel-scale': 2 },
      },
    },
  },
  task: {
    id: 'obj_task',
    title: '任务',
    titleField: 'name',
    history: false,
    schema: {
      type: 'object',
      properties: {
        name: { type: 'string', title: '任务名称' },
        start_date: { type: 'string', format: 'date', title: '开始日期' },
        due_date: { type: 'string', format: 'date', title: '截止日期' },
        progress: { type: 'number', title: '进度', 'x-zeokeel-type': 'percent' },
        parent: { type: 'string', format: 'uuid', title: '上级任务', 'x-zeokeel-ref': { object: 'task' } },
        predecessors: {
          type: 'array',
          title: '前置任务',
          items: { type: 'string', format: 'uuid' },
          'x-zeokeel-type': 'multiref',
          'x-zeokeel-ref': { object: 'task' },
        },
      },
    },
  },
  category: {
    id: 'obj_category',
    title: '资产分类',
    titleField: 'name',
    history: false,
    schema: {
      type: 'object',
      properties: {
        name: { type: 'string', title: '分类名称' },
        code: { type: 'string', title: '编码' },
        parent: { type: 'string', format: 'uuid', title: '上级分类', 'x-zeokeel-ref': { object: 'category' } },
        sort_no: { type: 'integer', title: '排序' },
      },
    },
  },
}

const views = {
  expense_pivot: {
    title: '部门月度费用',
    spec: {
      object: 'expense',
      type: 'pivot',
      pivot: {
        rows: ['category'],
        columns: [{ field: 'spent_on', trunc: 'month' }],
        metrics: [{ fn: 'sum', field: 'amount', as: 'amount' }],
        totals: { rows: true, columns: true },
      },
    },
  },
  plan: {
    title: '项目甘特',
    spec: {
      object: 'task',
      type: 'gantt',
      gantt: {
        startField: 'start_date',
        endField: 'due_date',
        titleField: 'name',
        progressField: 'progress',
        dependsOnField: 'predecessors',
        parentField: 'parent',
        scale: 'day',
      },
    },
  },
  category_tree: {
    title: '资产分类树',
    spec: {
      object: 'category',
      type: 'tree',
      tree: { parentField: 'parent', titleField: 'name', columns: ['code'], expandDepth: 1, orderBy: 'sort_no' },
    },
  },
}

function install(backend: MockBackend, crm: CrmScenario, opts: { taskReadonly?: boolean } = {}) {
  const expenses: Rec[] = [
    { id: 'e1', row_version: 1, title: '北京出差', category: 'travel', spent_on: '2026-10-12', amount: '1200.00' },
    { id: 'e2', row_version: 1, title: '上海出差', category: 'travel', spent_on: '2026-11-03', amount: '800.00' },
    { id: 'e3', row_version: 1, title: '客户午餐', category: 'meal', spent_on: '2026-11-20', amount: '230.50' },
    { id: 'e4', row_version: 1, title: '打印纸', category: 'office', spent_on: '2026-10-08', amount: '99.90' },
  ]
  const tasks = new Map<string, Rec>(
    [
      { id: 't1', row_version: 1, name: '一期交付', start_date: day(-3), due_date: day(10), progress: 0.4 },
      { id: 't2', row_version: 1, name: '需求调研', start_date: day(-3), due_date: day(0), progress: 1, parent: 't1' },
      {
        id: 't3',
        row_version: 1,
        name: '方案设计',
        start_date: day(2),
        due_date: day(5),
        progress: 0.2,
        parent: 't1',
        predecessors: ['t2'],
      },
    ].map((t) => [t.id, t as Rec]),
  )
  const cats: Rec[] = [
    { id: 'c1', row_version: 1, name: '电子设备', code: 'EL', sort_no: 1, parent: null },
    { id: 'c2', row_version: 1, name: '办公家具', code: 'FU', sort_no: 2, parent: null },
    { id: 'c11', row_version: 1, name: '笔记本电脑', code: 'EL-NB', sort_no: 1, parent: 'c1' },
    { id: 'c12', row_version: 1, name: '显示器', code: 'EL-MO', sort_no: 2, parent: 'c1' },
    { id: 'c111', row_version: 1, name: '轻薄本', code: 'EL-NB-1', sort_no: 1, parent: 'c11' },
  ]
  backend.on('crm.ui.manifest', (_a, ctx) => {
    const m = crm.manifest(ctx.user) as Manifest
    const objs = structuredClone(objects) as Record<
      string,
      { id: string; schema: { properties: Record<string, Record<string, unknown>> } }
    >
    if (opts.taskReadonly) {
      for (const f of ['start_date', 'due_date']) {
        const p = objs.task?.schema.properties[f]
        if (p) p['x-zeokeel-access'] = 'read'
      }
    }
    m.objects = { ...m.objects, ...objs }
    for (const [name, o] of Object.entries(objs)) m.objectIds[o.id] = name
    return {
      ...m,
      etag: `${m.etag}-m4views${opts.taskReadonly ? '-ro' : ''}`,
      views: { ...(m.views as object), ...views },
    }
  })
  backend.on('crm.expense.aggregate', (a) => aggregate(expenses, a))
  backend.on('crm.expense.query', () => ({ items: expenses, hasMore: false, nextCursor: null }))
  backend.on('crm.task.query', (a: Args) => ({
    items: [...tasks.values()].filter((t) => matches(t, a.filter)).map((t) => ({ ...t })),
    hasMore: false,
    nextCursor: null,
  }))
  backend.on('crm.task.aggregate', (a) => aggregate(tasks.values(), a))
  backend.on('crm.task.update', (a) => {
    const t = tasks.get(String(a.id))
    if (!t) throw new Error('not found')
    Object.assign(t, a, { row_version: t.row_version + 1 })
    return { ...t }
  })
  backend.on('crm.category.query', (a: Args) => ({
    items: cats.filter((c) => matches(c, a.filter)).sort((x, y) => Number(x.sort_no) - Number(y.sort_no)),
    hasMore: false,
    nextCursor: null,
  }))
  backend.on('crm.category.aggregate', (a) => aggregate(cats, a))
  return { tasks }
}

test('透视表：类别 × 月份交叉汇总，合计行列与总计，导出 CSV @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('admin')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/a/crm/views/expense_pivot')
  await expect(page.locator('[data-zk="page-header"] h1')).toHaveText('部门月度费用')
  const grid = page.locator('[data-pivot] table')
  await expect(grid.locator('thead th')).toHaveText(['费用类别', '2026年10月', '2026年11月', '合计'])
  // 枚举按声明顺序
  await expect(grid.locator('tbody th')).toHaveText(['差旅', '餐费', '办公'])
  const travel = grid.locator('tr[data-row="差旅"] td')
  await expect(travel).toHaveText(['¥1,200.00', '¥800.00', '¥2,000.00'])
  await expect(grid.locator('tr[data-row="餐费"] td').first()).toHaveText('–')
  const total = grid.locator('tr[data-row="total"]')
  await expect(total.locator('th')).toHaveText('总计')
  await expect(total.locator('td')).toHaveText(['¥1,299.90', '¥1,030.50', '¥2,330.40'])
  // 主查询 + 行合计 + 列合计 + 总计 = 4 次 aggregate
  await expect.poll(() => backend.callsOf('crm.expense.aggregate').length).toBe(4)
  const groupBys = backend.callsOf('crm.expense.aggregate').map((c) => JSON.stringify(c.args.groupBy ?? []))
  expect(groupBys).toContain('["category",{"field":"spent_on","trunc":"month"}]')
  expect(groupBys).toContain('[]')

  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: '导出 CSV' }).click()
  const d = await download
  expect(d.suggestedFilename()).toBe('部门月度费用.csv')
  const csv = await readFile(await d.path(), 'utf8')
  expect(csv.replace(/^﻿/, '').split('\r\n')).toEqual([
    '费用类别,2026年10月,2026年11月,合计',
    '差旅,1200.00,800.00,2000.00',
    '餐费,,230.50,230.50',
    '办公,99.90,,99.90',
    '合计,1299.90,1030.50,2330.40',
  ])
})

test('甘特图：任务树、条形与依赖线，拖动改期保存，切换月刻度 @mock', async ({ page, backend, crm, loginAs }) => {
  const { tasks } = install(backend, crm)
  await loginAs('admin')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/a/crm/views/plan')
  const chart = page.locator('[data-gantt]')
  await expect(chart).toHaveAttribute('data-scale', 'day')
  // 按上级缩进：一期交付在前，两个子任务随后
  await expect(chart.locator('[data-task-row]')).toHaveCount(3)
  await expect(chart.locator('[data-task-row]').first()).toContainText('一期交付')
  await expect(chart.locator('[data-dependency="t2>t3"]')).toHaveCount(1)
  await expect(chart.locator('[data-today-line]')).toBeVisible()
  await expect(page.getByText('拖动条形调整日期')).toBeVisible()
  // 时间窗过滤：开始 ≤ 窗口末日 且 结束 ≥ 窗口首日
  const q = backend.callsOf('crm.task.query')[0]
  expect(JSON.stringify(q?.args.filter)).toContain('"op":"lte"')

  // 拖动 "方案设计" 向右 2 天（按天刻度每天 36px）
  const bar = chart.locator('[data-bar="t3"]')
  await expect(bar).toHaveAccessibleName(/方案设计，.*至.*，完成 20%/)
  const box = await bar.boundingBox()
  if (!box) throw new Error('条形不可见')
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2)
  await page.mouse.down()
  await page.mouse.move(box.x + box.width / 2 + 40, box.y + box.height / 2, { steps: 4 })
  await page.mouse.move(box.x + box.width / 2 + 72, box.y + box.height / 2, { steps: 4 })
  await page.mouse.up()
  await expect.poll(() => backend.callsOf('crm.task.update').length).toBe(1)
  expect(backend.callsOf('crm.task.update')[0]?.args).toMatchObject({
    id: 't3',
    row_version: 1,
    start_date: day(4),
    due_date: day(7),
  })
  await expect(page.getByText(/已改为/)).toBeVisible()
  expect(tasks.get('t3')?.start_date).toBe(day(4))

  // 键盘：Shift + → 把结束日期延后一天
  await chart.locator('[data-bar="t2"]').focus()
  await page.keyboard.press('Shift+ArrowRight')
  await expect.poll(() => backend.callsOf('crm.task.update').length).toBe(2)
  expect(backend.callsOf('crm.task.update')[1]?.args).toMatchObject({ id: 't2', due_date: day(1) })
  expect(backend.callsOf('crm.task.update')[1]?.args).not.toHaveProperty('start_date')

  await page.locator('.ant-segmented-item', { hasText: '月' }).click()
  await expect(chart).toHaveAttribute('data-scale', 'month')
  await page.getByRole('button', { name: '往后' }).click()
  await expect(page.locator('[data-gantt-range]')).toBeVisible()
})

test('甘特图：日期字段不可写时只能查看，不能拖动 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm, { taskReadonly: true })
  await loginAs('admin')
  await page.goto('/a/crm/views/plan')
  await expect(page.locator('[data-bar="t3"]')).toBeVisible()
  await expect(page.getByText('你没有修改日期的权限，只能查看')).toBeVisible()
  await expect(page.locator('[data-bar-end]')).toHaveCount(0)
  await page.locator('[data-bar="t3"]').focus()
  await page.keyboard.press('ArrowRight')
  expect(backend.callsOf('crm.task.update')).toHaveLength(0)
})

test('树形视图：按层懒加载，自动展开第一层，子节点数，键盘展开 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('admin')
  await page.goto('/a/crm/views/category_tree')
  const tree = page.getByRole('treegrid', { name: '资产分类树' })
  await expect(tree.locator('thead th')).toHaveText(['分类名称', '编码'])
  // expandDepth: 1 → 根层中有子节点的 "电子设备" 自动展开
  await expect(tree.locator('[data-tree-node]')).toHaveCount(4)
  await expect(tree.locator('[data-tree-node="c1"]')).toHaveAttribute('aria-expanded', 'true')
  await expect(tree.locator('[data-tree-node="c1"]')).toContainText('2 项')
  await expect(tree.locator('[data-tree-node="c2"]')).not.toHaveAttribute('aria-expanded')
  await expect(tree.locator('[data-tree-node="c11"]')).toHaveAttribute('aria-level', '2')
  await expect(tree.locator('[data-tree-node="c11"] td').nth(1)).toHaveText('EL-NB')
  // 子层查询按上级 eq；子节点数一次 aggregate
  const agg = backend.callsOf('crm.category.aggregate')
  expect(agg[0]?.args).toMatchObject({ groupBy: ['parent'], filter: { field: 'parent', op: 'in' } })

  // 键盘：聚焦 "笔记本电脑"，右箭头展开第三层
  await tree.locator('[data-tree-node="c1"]').focus()
  await page.keyboard.press('ArrowDown')
  await expect(tree.locator('[data-tree-node="c11"]')).toBeFocused()
  await page.keyboard.press('ArrowRight')
  await expect(tree.locator('[data-tree-node="c111"]')).toBeVisible()
  await expect(tree.locator('[data-tree-node="c111"]')).toHaveAttribute('aria-level', '3')
  await page.keyboard.press('ArrowLeft')
  await expect(tree.locator('[data-tree-node="c111"]')).toHaveCount(0)
  // 点击箭头折叠 "电子设备"
  await tree.locator('[data-tree-toggle="c1"]').click()
  await expect(tree.locator('[data-tree-node]')).toHaveCount(2)
})

test('移动端：透视表与甘特图给出 "请在电脑上查看"，树形逐层列表 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('admin')
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/m/a/crm/views/expense_pivot')
  await expect(page.locator('[data-page="desktop-only"]')).toContainText('「部门月度费用」请在电脑上查看')
  await page.goto('/m/a/crm/views/plan')
  await expect(page.locator('[data-page="desktop-only"]')).toContainText('「项目甘特」请在电脑上查看')

  await page.goto('/m/a/crm/views/category_tree')
  const level = page.locator('.m-tree')
  await expect(level).toHaveAttribute('data-tree-level', '0')
  await expect(level.locator('[data-tree-node]')).toHaveCount(2)
  await expect(level.locator('[data-tree-node="c1"]')).toContainText('2 项')
  await level.locator('[data-tree-node="c1"]').click()
  await expect(level).toHaveAttribute('data-tree-level', '1')
  await expect(level.locator('[data-tree-node]')).toHaveCount(2)
  await expect(level.locator('.m-tree-crumbs')).toContainText('电子设备')
  await level.getByRole('button', { name: '全部' }).click()
  await expect(level).toHaveAttribute('data-tree-level', '0')
})
