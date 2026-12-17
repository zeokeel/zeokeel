// 沙盒生命周期（第六轮 r6sandbox，ADR-315～318）：管理员在 /admin/runtime 看到运行时被自动回收的原因（业务化文字，
// 不出现 idle / superseded 等代码）；空数据、手机宽度、深色模式；普通员工直访无权限。
import type { Page } from '@playwright/test'
import { installRuntimeAdmin } from '../../mock/runtimeAdmin.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: true })
}

test('管理员：运行时列表只有一个在运行，其余被自动回收并写明原因 @mock', async ({ page, backend, loginAs }) => {
  installRuntimeAdmin(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/runtime')
  const list = page.locator('[data-zk="runtime-list"]')
  await expect(list).toBeVisible()
  await expect(list.locator('[data-zk="runtime-state"]')).toHaveCount(4)
  await expect(list.locator('[data-zk="runtime-state"]', { hasText: '运行中' })).toHaveCount(1)
  // U15：列表直接显示回收原因；已停止的不显示未来的到期时间
  await expect(list).toContainText('回收原因')
  await expect(list.locator('[data-zk="runtime-end-reason"]')).toHaveCount(3)
  await expect(list.locator('[data-zk="runtime-end-reason"]', { hasText: '对话已删除，自动释放' })).toHaveCount(1)
  await expect(list.locator('[data-zk="runtime-end-reason"]', { hasText: '空闲超时自动回收' })).toHaveCount(1)
  await shot(page, 'sandbox-01-admin-list')

  // 被更近使用的沙箱取代
  const detailBtn = list.locator('[data-action="runtime-detail"]')
  await detailBtn.nth(1).click()
  const detail = page.locator('[data-zk="runtime-detail"]')
  await expect(detail).toContainText('同一员工有更近使用的沙箱，自动回收')
  await expect(detail).not.toContainText('superseded')
  await shot(page, 'sandbox-02-detail-superseded')
  await page.keyboard.press('Escape')

  // 对话已删除
  await detailBtn.nth(2).click()
  await expect(detail).toContainText('对话已删除，自动释放')
  await expect(detail).not.toContainText('conversation_deleted')
  await page.keyboard.press('Escape')

  // 空闲回收后再次使用时重建
  await detailBtn.nth(3).click()
  await expect(detail).toContainText('空闲超时自动回收')
  await expect(detail).toContainText('再次使用时重建')
  await expect(detail).not.toContainText('reuse-terminal')
  await shot(page, 'sandbox-03-detail-idle')
})

test('管理员：没有任何运行时时显示业务化空态 @mock', async ({ page, backend, loginAs }) => {
  installRuntimeAdmin(backend, { empty: true })
  await loginAs('admin')
  await page.goto('/admin/runtime')
  await expect(page.locator('[data-zk="runtime-list"]')).toBeVisible()
  await expect(page.locator('[data-zk="runtime-list"] [data-zk="runtime-state"]')).toHaveCount(0)
  await shot(page, 'sandbox-04-empty')
})

test('管理员：手机宽度 + 深色模式下详情可读、页面不横向溢出 @mock', async ({ page, backend, loginAs }) => {
  installRuntimeAdmin(backend)
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('admin')
  await page.goto('/admin/runtime')
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  const list = page.locator('[data-zk="runtime-list"]')
  await expect(list).toBeVisible()
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
  expect(overflow).toBeLessThanOrEqual(1)
  await list.locator('[data-action="runtime-detail"]').nth(1).click()
  await expect(page.locator('[data-zk="runtime-detail"]')).toContainText('同一员工有更近使用的沙箱，自动回收')
  await shot(page, 'sandbox-05-mobile-dark')
})

test('普通员工直访运行时管理页：无权限，不显示管理内容 @mock', async ({ page, backend, loginAs }) => {
  installRuntimeAdmin(backend)
  await loginAs('sales1')
  await page.goto('/admin/runtime')
  await expect(page.locator('[data-zk="runtime-list"]')).toHaveCount(0)
  await shot(page, 'sandbox-06-employee-forbidden')
})
