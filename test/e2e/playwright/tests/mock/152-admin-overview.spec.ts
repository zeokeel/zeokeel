// 管理概览（/admin，ADR-487）：入口页顶部汇总 "需要处理" 与关键数字，每项都能一键去处理；下方仍是全部管理入口。
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('管理概览：列出需要处理的事项与关键数字，点 "去处理" 到对应页面 @mock', async ({ page, backend, loginAs }) => {
  backend.on('platform.agent.readiness', () => ({
    ready: true,
    billingMode: 'metering',
    items: [
      { key: 'model', status: 'ok', blocking: false, facts: { model: 'qwen' } },
      { key: 'price', status: 'warn', blocking: false, facts: { models: ['qwen'], missingModels: ['qwen'] } },
    ],
  }))
  backend.on('platform.system.status', () => ({
    checkedAt: '2026-12-19T00:00:00Z',
    database: { serverVersion: '19', schemaVersion: 69 },
    instances: [],
    jobs: [],
    apps: { active: 1 },
    assistant: { enabled: true, configured: true, tokensToday: 52659 },
    health: {
      assistant: { status: 'ok', running: 2 },
      billing: { status: 'ok', enforced: false },
      runtime: { status: 'ok', enabled: true },
      ops: { checks: [{ id: 'disk_space', name: '磁盘空间', status: 'warning', message: '剩余 8%' }], failedJobs: [] },
    },
  }))
  await loginAs('admin')
  await page.goto('/admin')
  const overview = page.locator('[data-zk="admin-overview"]')
  await expect(overview.locator('[data-attention="readiness.price"]')).toContainText('qwen 还没有价目')
  await expect(overview.locator('[data-attention="check.disk_space"]')).toContainText('剩余 8%')
  await expect(overview).toContainText('52,659')
  // 全部管理入口仍在下面
  await expect(page.locator('[data-zk="nav-section"]').first()).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('admin-overview.png') })
  await overview.locator('[data-attention="readiness.price"] a').click()
  await expect(page).toHaveURL(/\/admin\/models\/billing\?tab=prices&model=qwen/)
})

test('全局搜索也搜功能页：输入 "价目" 出现 "模型与计费"，回车直达（ADR-489）@mock', async ({ page, loginAs }) => {
  await loginAs('admin')
  await page.goto('/apps')
  const box = page.locator('[data-zk="app-sider"]').getByRole('searchbox')
  await box.fill('价目')
  const hit = page.locator('[data-zk="search-page"]').first()
  await expect(hit).toContainText('模型与计费')
  await expect(hit).toContainText('管理后台')
  await page.screenshot({ path: test.info().outputPath('search-pages.png') })
  await box.press('Enter')
  await expect(page).toHaveURL(/\/admin\/models/)
})

test('管理后台侧栏平铺：各分组下的入口直接可见，不用展开（ADR-490）@mock', async ({ page, loginAs }) => {
  await loginAs('admin')
  await page.goto('/admin/users')
  const nav = page.locator('[data-zk="app-sider"] [data-zk="admin-nav"]')
  await expect(nav.locator('a[href="/admin/audit"]')).toBeVisible()
  await expect(nav.locator('a[href="/admin/models"]')).toBeVisible()
  await expect(nav.locator('.ant-menu-submenu')).toHaveCount(0)
  await page.screenshot({ path: test.info().outputPath('admin-nav.png'), fullPage: true })
})
