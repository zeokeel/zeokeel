// 浏览器插件：安装引导、连接这台浏览器（连接码）、已连接、移除、管理员总开关与概况、对话中的「去连接浏览器」（ADR-191～194）。
import { installAssistantBrowserOffline, installBrowser } from '../../mock/browser.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.BROWSER_SHOTS_DIR

test('员工：未连接时看到安装引导，点「连接这台浏览器」得到连接码并写入地址栏，插件确认后显示已连接 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const state = installBrowser(backend, Object.values(crm.users))
  await loginAs('sales1')
  await page.goto('/me/browser')
  const card = page.locator('[data-zk="browser-connection"]')
  await expect(card).toContainText('第 1 步：安装浏览器插件')
  await expect(card.getByRole('link', { name: '下载插件安装包' })).toHaveAttribute('href', '/browser/extension.zip')
  await expect(card.locator('[data-zk="install-steps-chrome"]')).toContainText('加载已解压的扩展程序')
  await card.getByRole('tab', { name: 'Edge' }).click()
  await expect(card.locator('[data-zk="install-steps-edge"]')).toContainText('edge://extensions')
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/1-install.png`, fullPage: true })

  await card.getByRole('button', { name: '连接这台浏览器' }).click()
  await expect(card.locator('[data-zk="browser-pair-code"]')).toContainText('ABCD-EFGH')
  await expect(card).toContainText('请在浏览器插件中确认连接')
  await expect.poll(() => page.evaluate(() => window.location.hash)).toContain('zk-pair=ABCD-EFGH')
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/2-pairing.png`, fullPage: true })

  state.pairOnNextList = true
  await expect(card.locator('[data-zk="browser-device"]')).toContainText('已连接：Chrome · Windows', {
    timeout: 10_000,
  })
  await expect(card.locator('[data-zk="browser-pairing"]')).toHaveCount(0)
  await expect.poll(() => page.evaluate(() => window.location.hash)).toBe('')
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/3-connected.png`, fullPage: true })

  // 移除（断开/撤销）
  await card.getByRole('button', { name: '移除' }).click()
  await page.getByRole('button', { name: '移除' }).last().click()
  await expect(card).toContainText('还没有连接浏览器')
  expect(backend.callsOf('platform.browser.device.revoke')[0]?.args).toMatchObject({ deviceId: 'dev-1' })
})

test('管理员：看到全员连接概况，关闭浏览器连接后员工页面说明已关闭 @mock', async ({ page, backend, crm, loginAs }) => {
  const state = installBrowser(backend, Object.values(crm.users))
  state.devices.push({
    id: 'dev-9',
    userId: crm.users.sales1.id,
    name: 'macOS',
    browser: 'edge',
    online: true,
    createdAt: '2026-12-01T00:00:00Z',
  })
  await loginAs('admin')
  await page.goto('/admin/browser')
  const ov = page.locator('[data-zk="browser-admin-overview"]')
  await expect(ov).toContainText('张销售')
  await expect(ov).toContainText('Edge · macOS')
  await expect(ov.getByRole('link', { name: '查看浏览器操作审计' })).toHaveAttribute(
    'href',
    '/admin/audit?capabilityId=platform.browser.evaluate',
  )
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/5-admin.png`, fullPage: true })
  await ov.getByRole('switch', { name: '浏览器连接总开关' }).click()
  await page.getByRole('button', { name: '关闭' }).click()
  await expect(ov.locator('[data-zk="browser-enabled-state"]')).toHaveText('已关闭')
  expect(backend.callsOf('platform.browser.policy.set')[0]?.args).toMatchObject({ enabled: false })

  await loginAs('sales1')
  await page.goto('/me/browser')
  await expect(page.locator('[data-zk="browser-disabled"]')).toContainText('管理员已关闭浏览器连接')
  await expect(page.getByRole('button', { name: '连接这台浏览器' })).toHaveCount(0)
})

test('对话：助理需要浏览器但插件不在线 → 提示原因与「去连接浏览器」，点击进入我的浏览器 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  installBrowser(backend, Object.values(crm.users))
  installAssistantBrowserOffline(backend)
  await loginAs('sales1')
  await page.goto('/assistant/c/01930000-0000-7000-8000-00000000b001')
  const prompt = page.locator('[data-zk="chat-browser-connect"]')
  await expect(prompt).toContainText('需要连接你的浏览器')
  await expect(prompt).toContainText('需要打开供应商门户查看订单状态')
  // 提示卡后不应紧跟「已完成。」这类矛盾回复
  await expect(page.getByText('已完成', { exact: false })).toHaveCount(0)
  await expect(page.getByText('连接浏览器后我会继续')).toBeVisible()
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/4-chat-offline.png`, fullPage: true })
  // 按钮样式的站内链接（LinkButton，ADR-480）
  await prompt.getByRole('link', { name: '去连接浏览器' }).click()
  await expect(page).toHaveURL(/\/me\/browser$/)
  await expect(page.locator('[data-zk="browser-connection"]')).toBeVisible()
})
