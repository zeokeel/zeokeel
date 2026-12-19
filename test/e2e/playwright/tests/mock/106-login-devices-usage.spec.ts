// 登录设备（ADR-292）：员工在 "安全设置" 查看本人登录设备、下线单个、退出其他所有设备；管理员在用户管理按设备下线。
// 应用使用情况（ADR-291）：工作室概览的 "使用情况" 与独立的使用情况页。
import type { Page } from '@playwright/test'
import { installAdminOps } from '../../mock/adminOps.ts'
import { rowMenuItem } from '../../pages/rowActions.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: true })
}

test('员工查看登录设备 → 下线一台 → 退出其他所有设备 @mock', async ({ page, backend, loginAs }) => {
  const ops = installAdminOps(backend)
  const me = backend.users.get('sales1')?.id ?? ''
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/me/security')
  const card = page.locator('[data-zk="my-login-sessions"]')
  await card.scrollIntoViewIfNeeded()
  await expect(card).toContainText('登录设备')
  await expect(card).toContainText('当前设备')
  await expect(card).toContainText('企业微信 · iOS')
  await expect(card).toContainText('203.0.113.24（公网）')
  await expect(card).toContainText('Safari · macOS')
  // 当前设备不能单独下线
  await expect(card.locator('[data-action="session-revoke"]')).toHaveCount(2)
  await shot(page, 'login-devices-01-list')

  await card.locator('[data-action="session-revoke"]').first().click()
  await page.locator('.ant-modal-confirm .ant-btn-dangerous').click()
  await expect(page.getByText('已下线')).toBeVisible()
  await expect(card).not.toContainText('企业微信 · iOS')
  expect(ops.sessions.filter((s) => s.userId === me)).toHaveLength(2)

  await card.locator('[data-action="session-revoke-others"]').click()
  await expect(page.locator('.ant-modal-confirm')).toContainText('当前设备不受影响')
  await shot(page, 'login-devices-02-revoke-others')
  await page.locator('.ant-modal-confirm .ant-btn-dangerous').click()
  await expect(page.getByText('已让 1 台设备退出登录')).toBeVisible()
  await expect(card.locator('[data-action="session-revoke-others"]')).toHaveCount(0)
  expect(ops.sessions.filter((s) => s.userId === me).map((s) => s.current)).toEqual([true])
})

test('手机宽度下登录设备列表不溢出 @mock', async ({ page, backend, loginAs }) => {
  installAdminOps(backend)
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/me/security')
  const card = page.locator('[data-zk="my-login-sessions"]')
  await card.scrollIntoViewIfNeeded()
  await expect(card).toContainText('退出其他所有设备')
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
  expect(overflow).toBeLessThanOrEqual(1)
  await shot(page, 'login-devices-03-mobile')
})

test('管理员在用户管理查看某员工的登录设备并下线 @mock', async ({ page, backend, loginAs }) => {
  const ops = installAdminOps(backend)
  const sales = backend.users.get('sales1')
  if (!sales) throw new Error('缺少模拟员工')
  backend.on('platform.user.list', () => ({
    items: [
      { id: sales.id, username: 'sales1', displayName: '销售一', status: 'active', isService: false, departments: [] },
    ],
  }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/users')
  const row = page.getByRole('row').filter({ hasText: '销售一' })
  await (await rowMenuItem(page, row, '登录设备')).click()
  const drawer = page.locator('.ant-drawer').filter({ hasText: '登录设备 · 销售一' })
  await expect(drawer.locator('[data-zk="login-sessions"]')).toContainText('企业微信 · iOS')
  await expect(drawer).not.toContainText('当前设备')
  await expect(drawer.locator('[data-action="session-revoke"]')).toHaveCount(3)
  await shot(page, 'login-devices-04-admin')
  await drawer.locator('[data-action="session-revoke"]').first().click()
  await page.locator('.ant-modal-confirm .ant-btn-dangerous').click()
  await expect(drawer.locator('[data-action="session-revoke"]')).toHaveCount(2)
  await drawer.locator('[data-action="session-revoke-all"]').click()
  await page.locator('.ant-modal-confirm .ant-btn-dangerous').click()
  await expect(drawer).toContainText('没有登录中的设备')
  expect(ops.sessions.filter((s) => s.userId === sales.id)).toHaveLength(0)
})

test('工作室概览显示使用情况：活跃、卡住的审批、数据增长、助理调用与最近错误 @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  installAdminOps(backend)
  backend.on('crm.assistant.status', () => ({ configured: true }))
  backend.on('crm.assistant.conversation.list', () => ({ items: [] }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/studio/crm')
  const usage = page.locator('[data-zk="app-usage"]')
  await expect(usage).toBeVisible()
  for (const text of [
    '近 7 天活跃',
    '18',
    '卡住的审批',
    '报价单 Q-2026-118 审批',
    '等待 王经理 处理',
    '已超时',
    '数据增长',
    '客户',
    '1286',
    '助理调用（30 天）',
    '失败率 3.2%',
    '最近错误',
    '提交报价单',
    '填写问题',
    '系统问题',
    '各角色人数',
    '销售经理',
  ]) {
    await expect(usage, text).toContainText(text)
  }
  await usage.scrollIntoViewIfNeeded()
  await shot(page, 'usage-01-overview')

  await page.goto('/studio/crm/usage')
  await expect(page.locator('[data-page="studio-usage"]')).toContainText('哪些审批卡住了')
  await expect(page.locator('[data-zk="usage-daily"] svg[role="img"]')).toHaveAttribute('aria-label', /每日活跃人数/)
  await shot(page, 'usage-02-page')
  await page.setViewportSize({ width: 375, height: 812 })
  await page.waitForTimeout(300)
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
  expect(overflow).toBeLessThanOrEqual(1)
  await shot(page, 'usage-03-mobile')
})
