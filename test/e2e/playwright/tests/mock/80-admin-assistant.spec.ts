// 管理员 AI 助理旅程（第 20.6.6 节、ADR-209～214）：就绪清单 → 计费概览（只计量横幅 + 开启前检查）→
// 部门用量深链 → 成员明细深链 → 375 宽度不挤压、不横向滚动；侧栏「AI 助理」分组高亮正确。
import type { Page } from '@playwright/test'
import type { Args, MockBackend } from '../../mock/backend.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const NOW = new Date()
// 页面按 Playwright 的 timezoneId（Asia/Shanghai）取当前月份；CI 的 Node 在 UTC 时不能直接用本地月份。
const NOW_PARTS = new Intl.DateTimeFormat('en-US', {
  timeZone: 'Asia/Shanghai',
  year: 'numeric',
  month: '2-digit',
}).formatToParts(NOW)
const part = (type: string) => NOW_PARTS.find((p) => p.type === type)?.value ?? ''
const PERIOD = `${part('year')}-${part('month')}`

function install(backend: MockBackend, opts: { enforcing?: boolean; pricesComplete?: boolean } = {}) {
  const users = [...backend.users.values()]
  const [u1, u2, u3, u4] = [users[0], users[1] ?? users[0], users[2] ?? users[0], users[3] ?? users[0]]
  if (!u1 || !u2 || !u3 || !u4) throw new Error('缺少模拟用户')
  const member = (u: { id: string; displayName: string }) => ({ id: u.id, displayName: u.displayName, isPrimary: true })
  backend.on('platform.org.tree', () => ({
    departments: [
      { id: 'd-legal', name: '法务部', parentId: null, depth: 0, members: [member(u1), member(u2)] },
      { id: 'd-rd', name: '研发部', parentId: null, depth: 0, members: [member(u3), member(u4)] },
    ],
  }))
  const state = { enforcing: opts.enforcing ?? false, suspended: [] as string[] }
  backend.on('platform.agent.readiness', () => ({
    ready: true,
    billingMode: state.enforcing ? 'enforcing' : 'metering',
    items: [
      { key: 'assistant_enabled', status: 'ok', blocking: false, facts: { setting: 'assistant.enabled' } },
      { key: 'model', status: 'ok', blocking: false, facts: { model: 'deepseek-v4' } },
      opts.pricesComplete
        ? { key: 'price', status: 'ok', blocking: false, facts: { models: 1, missingModels: [] } }
        : { key: 'price', status: 'warn', blocking: false, facts: { models: 2, missingModels: ['qwen-max'] } },
      { key: 'billing', status: 'info', blocking: false, facts: { enabled: state.enforcing } },
      { key: 'budget', status: 'ok', blocking: false, facts: { orgAvailable: 37699.5 } },
      { key: 'runtime', status: 'warn', blocking: false, facts: { reason: 'userns 不可用' } },
      { key: 'browser', status: 'off', blocking: false, facts: {} },
      { key: 'skills', status: 'info', blocking: false, facts: { enabled: 1 } },
      { key: 'mcp', status: 'info', blocking: false, facts: { grants: 0 } },
      { key: 'suspended', status: 'info', blocking: false, facts: { count: state.suspended.length } },
    ],
  }))
  const acc = (id: string, ownerType: string, ownerId: string, budget: number, used: number) => ({
    id,
    ownerType,
    ownerId,
    period: `${PERIOD}-01`,
    budget,
    used,
    carryOver: 0,
    updatedAt: NOW.toISOString(),
  })
  backend.on('platform.billing.account.list', () => ({
    items: [
      acc('a-org', 'org', 'org', 50000, 12300.5),
      acc('a-legal', 'department', 'd-legal', 12000, 11200),
      acc('a-rd', 'department', 'd-rd', 1000, 300),
    ],
  }))
  backend.on('platform.billing.price.list', () => ({
    items: [
      {
        modelId: 'deepseek-v4',
        inputPerMtok: 2,
        outputPerMtok: 8,
        cacheReadPerMtok: 0.5,
        currency: 'CNY',
        effectiveFrom: `${PERIOD}-01T00:00:00Z`,
        effectiveTo: null,
      },
    ],
  }))
  const costs: Record<string, number> = { [u1.id]: 11000.25, [u2.id]: 200, [u3.id]: 150, [u4.id]: 100.25 }
  const deptOf = (id: string) => (id === u1.id || id === u2.id ? 'd-legal' : 'd-rd')
  backend.on('platform.billing.usage.summary', (a: Args) => {
    const dept = a.departmentId as string | undefined
    const user = a.userId as string | undefined
    const ids = Object.keys(costs).filter((id) => (!dept || deptOf(id) === dept) && (!user || id === user))
    const byKey: Record<string, number> = {}
    for (const id of ids) {
      const key =
        a.groupBy === 'user'
          ? id
          : a.groupBy === 'department'
            ? deptOf(id)
            : a.groupBy === 'app'
              ? 'crm'
              : 'deepseek-v4'
      byKey[key] = (byKey[key] ?? 0) + (costs[id] ?? 0)
    }
    const items = Object.entries(byKey).map(([key, cost]) => ({
      key,
      calls: 12,
      inputTokens: 120000,
      outputTokens: 34000,
      cacheReadTokens: 0,
      cost,
      currency: 'CNY',
    }))
    const total = items.reduce((s, i) => s + i.cost, 0)
    return {
      groupBy: a.groupBy,
      items,
      totals: {
        calls: 12 * items.length,
        inputTokens: 120000 * items.length,
        outputTokens: 34000 * items.length,
        cacheReadTokens: 0,
        costs: [{ currency: 'CNY', cost: total }],
      },
      truncated: false,
    }
  })
  backend.on('platform.billing.usage.query', (a: Args) => {
    const user = a.userId as string | undefined
    const ids = Object.keys(costs).filter((id) => !user || id === user)
    return {
      items: ids.map((id, i) => ({
        id: i + 1,
        at: NOW.toISOString(),
        userId: id,
        departmentId: deptOf(id),
        app: 'crm',
        purpose: 'personal',
        taskId: `t-${i}`,
        modelId: 'deepseek-v4',
        inputTokens: 1200,
        outputTokens: 340,
        cacheReadTokens: 0,
        cost: 0.0312,
        currency: 'CNY',
      })),
    }
  })
  backend.on('platform.assistant.suspension.list', () => ({
    items: state.suspended.map((userId) => ({ userId, at: NOW.toISOString(), by: u1.id })),
  }))
  backend.on('platform.assistant.suspension.set', (a: Args) => {
    const id = String(a.userId)
    state.suspended = a.suspended ? [...new Set([...state.suspended, id])] : state.suspended.filter((x) => x !== id)
    return { userId: id, suspended: Boolean(a.suspended) }
  })
  const defaults: Record<string, unknown> = {}
  backend.on('platform.settings.get', () => ({ settings: { ...defaults } }))
  backend.on('platform.settings.update', (a: Args) => {
    if (a.key === 'billing.enforce') state.enforcing = Boolean(a.value)
    if (a.values) Object.assign(defaults, a.values as Record<string, unknown>)
    return { key: a.key, value: a.value }
  })
  return { u1, u2, u3, u4, state, defaults }
}

async function noHorizontalOverflow(page: Page) {
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
  expect(overflow).toBeLessThanOrEqual(1)
}

test('就绪清单：业务化结论与每项去配置；计费关闭时可从清单开启 @mock', async ({ page, backend, loginAs }) => {
  install(backend)
  await loginAs('admin')
  await page.goto('/admin/assistant')
  await expect(page.locator('[data-zk="readiness-verdict"]')).toHaveAttribute('data-ready', 'true')
  await expect(page.getByText('员工现在就可以使用 AI 助理')).toBeVisible()
  await expect(page.getByText('qwen-max 还没有价目')).toBeVisible()
  await expect(page.getByText('当前只记录用量，不拦截').first()).toBeVisible()
  // 侧栏：AI 分组展开并高亮当前项（ADR-421：启用与概览改名助理设置）
  await expect(page.locator('.ant-menu-item-selected').first()).toContainText('助理设置')
  // 价目缺失一键跳到预填模型的改价对话框
  await page.locator('[data-action="readiness-go-price"]').click()
  await expect(page).toHaveURL(/\/admin\/models\/billing\?tab=prices&model=qwen-max/)
  await expect(page.getByRole('dialog')).toBeVisible()
})

test('开启前检查：缺价目时不能开启，并给出去处理的入口 @mock', async ({ page, backend, loginAs }) => {
  const { state } = install(backend)
  await loginAs('admin')
  await page.goto('/admin/billing')
  await page.locator('[data-action="billing-enable"]').click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('qwen-max')
  await expect(dialog.locator('[data-action="billing-enable-confirm"]')).toBeDisabled()
  expect(state.enforcing).toBe(false)
})

test('计费概览：只计量横幅 → 开启前检查通过 → 横幅变为已开启 @mock', async ({ page, backend, loginAs }) => {
  const { state } = install(backend, { pricesComplete: true })
  await loginAs('admin')
  await page.goto('/admin/billing')
  const banner = page.locator('[data-zk="billing-mode"]')
  await expect(banner).toHaveAttribute('data-mode', 'metering')
  await expect(banner).toContainText('当前只记录用量，不拦截')
  await expect(page.locator('[data-zk="billing-kpi-spent"]')).toHaveText('¥11,450.50')
  await expect(page.getByText('法务部 已用 93% 预算')).toBeVisible()
  // 首屏是概览，不铺明细
  await expect(page.locator('[data-zk="billing-usage"]')).toHaveCount(0)
  await page.locator('[data-action="billing-enable"]').click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('价目和组织额度都已就绪')
  await dialog.locator('[data-action="billing-enable-confirm"]').click()
  await expect(banner).toHaveAttribute('data-mode', 'enforcing')
  expect(state.enforcing).toBe(true)
})

test('部门用量深链 ?dept=、成员明细深链 ?tab=usage&user=；暂停一名员工的助理 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  const { u1, state } = install(backend)
  await loginAs('admin')
  await page.goto('/admin/billing')
  await page.locator('[data-zk="billing-dept-row"]').filter({ hasText: '法务部' }).first().click()
  await expect(page).toHaveURL(/\/admin\/models\/usage\?dept=d-legal/)
  await expect(page.locator('[data-zk="dept-usage-budget"]')).toContainText('法务部 · 预算执行')
  await expect(page.locator('[data-zk="dept-usage-used"]')).toHaveText('¥11,200.25')
  await expect(page.locator('[data-zk="billing-member-row"][data-anomaly="true"]')).toHaveCount(0)
  // 成员名 → 用量明细（按员工筛选）
  await page.locator('[data-zk="billing-member-name"]').filter({ hasText: u1.displayName }).first().click()
  await expect(page).toHaveURL(new RegExp(`tab=usage&user=${u1.id}`))
  await expect(page.locator('[data-zk="usage-user"]').first()).toContainText(u1.displayName)
  await expect(page.locator('[data-zk="usage-cost"]').first()).toHaveText('¥0.03')
  // 暂停
  await page.goto('/admin/billing')
  const row = page.locator('[data-zk="billing-member-row"]').filter({ hasText: u1.displayName }).first()
  await row.locator('[data-action="row-more"]').click()
  await page.getByRole('menuitem', { name: '暂停助理' }).click()
  await page.getByRole('button', { name: '暂停' }).last().click()
  await expect.poll(() => state.suspended).toContain(u1.id)
  await expect(row).toContainText('已暂停')
})

test('375 宽度：计费概览与部门用量不横向滚动，部门预算行不挤压 @mock', async ({ page, backend, loginAs }) => {
  install(backend)
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('admin')
  await page.goto('/admin/billing')
  await expect(page.locator('[data-zk="billing-kpis"]')).toBeVisible()
  await noHorizontalOverflow(page)
  const deptRow = page.locator('[data-zk="billing-dept-row"]').first()
  // 行占满所在卡片的内容宽度（不被右侧列挤成窄条）
  const box = await deptRow.boundingBox()
  const card = await page.locator('[data-zk="billing-departments"]').boundingBox()
  expect(box?.width ?? 0).toBeGreaterThan((card?.width ?? 999) * 0.8)
  // 金额与百分比不换成竖排：金额单行
  const amount = deptRow.locator('[data-zk="billing-dept-amount"]')
  const ab = await amount.boundingBox()
  expect(ab?.height ?? 99).toBeLessThan(30)
  await page.screenshot({ path: test.info().outputPath('billing-375.png'), fullPage: true })
  await page.goto('/admin/usage?dept=d-legal')
  await expect(page.locator('[data-zk="dept-usage-budget"]')).toBeVisible()
  await noHorizontalOverflow(page)
  await page.goto('/admin/billing?tab=usage')
  await expect(page.locator('[data-zk="billing-usage-filters"]')).toBeVisible()
  await noHorizontalOverflow(page)
})

test('预算页签：设置默认额度（新员工 / 新部门按需开通时使用） @mock', async ({ page, backend, loginAs }) => {
  const { defaults } = install(backend)
  await loginAs('admin')
  await page.goto('/admin/billing?tab=budgets')
  const card = page.locator('[data-zk="billing-defaults"]')
  await expect(card.locator('[data-zk="billing-default-user"]')).toHaveText('不限')
  await card.locator('[data-action="billing-defaults-edit"]').click()
  await page
    .locator('input[data-field="default-user-budget"], [data-field="default-user-budget"] input')
    .first()
    .fill('200')
  await page.locator('[data-action="billing-defaults-save"]').click()
  await expect(card.locator('[data-zk="billing-default-user"]')).toHaveText('¥200.00')
  expect(defaults['billing.default_user_budget']).toBe(200)
  expect(defaults['billing.default_department_budget']).toBe(0)
})

test('用量筛选：按名称选择应用（不再手填应用标识），按应用聚合显示应用名称 @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  install(backend)
  await loginAs('admin')
  await page.goto('/admin/billing?tab=usage&group=app')
  const filter = page.locator('[data-zk="billing-app-filter"]')
  await expect(filter).toBeVisible()
  await filter.click()
  await page.keyboard.type('客户')
  await page.locator('.ant-select-item-option', { hasText: '客户关系管理' }).click()
  await expect(page).toHaveURL(/[?&]app=crm/)
  await expect.poll(() => backend.callsOf('platform.billing.usage.summary').at(-1)?.args.app).toBe('crm')
  await expect(page.locator('[data-zk="summary-key"]').first()).toHaveText('客户关系管理')
  await page.screenshot({ path: test.info().outputPath('usage-app-filter.png') })
})
