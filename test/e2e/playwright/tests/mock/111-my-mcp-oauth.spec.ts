// 自定义连接的登录授权（第 23.5.6.1、23.5.7.3 节 D，ADR-377～380）：
// 添加向导 → 需要登录授权 → 去授权（新窗口 → 回调页 → 自动关闭）→ 已授权看到工具 → 完成；
// 弹窗被拦截给链接；授权窗口关了没完成停在 "正在等待授权结果"；对方拒绝给原因；不支持自动登记时填 Client ID；
// 取消不留下连接；授权过期的卡片 "需要重新授权"，从助理链接直达并重新授权。员工界面不出现技术词。
import type { Page } from '@playwright/test'
import { installPersonalMcp, seedPersonalMcp } from '../../mock/personalMcp.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

const TECH = /OAuth|oauth|token|Token|scope|PKCE/

async function openWizard(page: Page, title: string, url: string) {
  await page.goto('/me/mcp-connections')
  await page.locator('[data-action="my-mcp-add"]').first().click()
  const drawer = page.getByRole('dialog').filter({ has: page.locator('[data-field="title"]') })
  await drawer.locator('[data-field="title"]').fill(title)
  await drawer.locator('[data-field="url"]').fill(url)
  await drawer.locator('[data-action="my-mcp-connect"]').click()
  return drawer
}

async function visibleText(page: Page, selector: string): Promise<string> {
  return page.locator(selector).first().innerText()
}

test('需要登录授权：去授权 → 新窗口回调后自动关闭 → 已授权看到工具 → 完成 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  const m = installPersonalMcp(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  const drawer = await openWizard(page, '在线文档', 'https://docs.example.com/oauth/mcp')
  await expect(drawer.locator('[data-zk="my-mcp-need-auth"]')).toContainText('这个服务需要你登录授权')
  // 授权完成前没有连接
  expect(m.servers).toHaveLength(0)
  await shot(page, 'oauth-01-need-auth')
  expect(await visibleText(page, '[data-zk="my-mcp-wizard"]')).not.toMatch(TECH)

  const popupP = page.waitForEvent('popup')
  await drawer.locator('[data-action="my-mcp-authorize"]').click()
  const popup = await popupP
  // 回调页完成授权后通知原页面并自动关闭
  await popup.waitForEvent('close', { timeout: 15_000 })
  const auth = drawer.locator('[data-zk="my-mcp-auth"]')
  await expect(auth).toHaveAttribute('data-phase', 'done')
  await expect(auth).toContainText('已授权，读取到 2 个工具')
  await expect(auth).toContainText('查看工单')
  await shot(page, 'oauth-02-done')
  expect(backend.callsOf('platform.federation.mine.auth.finish').at(-1)?.args).toMatchObject({
    code: expect.any(String),
  })
  await drawer.locator('[data-action="my-mcp-finish"]').click()
  const card = page.locator('[data-zk="my-mcp-server"]')
  await expect(card).toHaveCount(1)
  await expect(card).toContainText('已登录授权')
  await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('可用 · 2 个工具')
  // 完成时不再调用 mine.add（授权成功时已创建）
  expect(backend.callsOf('platform.federation.mine.add')).toHaveLength(0)
  expect(m.servers).toHaveLength(1)
})

test('弹窗被拦截：给出打开授权页的链接，在新标签页完成后原页面自动继续 @mock', async ({ page, backend, loginAs }) => {
  installPersonalMcp(backend)
  await page.addInitScript(() => {
    window.open = () => null
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  const drawer = await openWizard(page, '在线文档', 'https://docs.example.com/oauth/mcp')
  await drawer.locator('[data-action="my-mcp-authorize"]').click()
  const auth = drawer.locator('[data-zk="my-mcp-auth"]')
  await expect(auth).toHaveAttribute('data-phase', 'blocked')
  await expect(auth).toContainText('浏览器拦截了授权窗口')
  await shot(page, 'oauth-03-blocked')
  const tabP = page.context().waitForEvent('page')
  await auth.locator('[data-action="my-mcp-auth-link"]').click()
  const tab = await tabP
  // 新标签页（没有原页面可通知）：显示 "授权完成，可以关闭这个页面"
  await expect(tab.locator('[data-zk="my-mcp-callback"]')).toContainText('授权完成', { timeout: 15_000 })
  await shot(tab, 'oauth-04-callback-tab')
  await tab.close()
  // 原页面轮询到完成
  await expect(auth).toHaveAttribute('data-phase', 'done', { timeout: 10_000 })
})

test('授权窗口关了还没完成：停在 "正在等待授权结果"，可重新打开；取消不留下连接 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  const m = installPersonalMcp(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  const drawer = await openWizard(page, '慢服务', 'https://slow.example.com/oauth/slow/mcp')
  const popupP = page.waitForEvent('popup')
  await drawer.locator('[data-action="my-mcp-authorize"]').click()
  const popup = await popupP
  const auth = drawer.locator('[data-zk="my-mcp-auth"]')
  await expect(auth).toHaveAttribute('data-phase', 'waiting')
  await expect(auth).toContainText('正在等待你在新窗口里完成授权')
  await popup.close()
  await expect(auth).toHaveAttribute('data-phase', 'notDone', { timeout: 10_000 })
  await expect(auth).toContainText('正在等待授权结果')
  await shot(page, 'oauth-05-not-done')
  const againP = page.waitForEvent('popup')
  await auth.locator('[data-action="my-mcp-auth-reopen"]').click()
  const again = await againP
  await expect(auth).toHaveAttribute('data-phase', 'waiting')
  await again.close()
  await expect(auth).toHaveAttribute('data-phase', 'notDone', { timeout: 10_000 })
  await auth.locator('[data-action="my-mcp-auth-cancel"]').click()
  await expect(drawer.locator('[data-zk="my-mcp-auth"]')).toHaveCount(0)
  expect(backend.callsOf('platform.federation.mine.auth.cancel')).toHaveLength(1)
  expect(m.flows.at(-1)?.status).toBe('expired')
  expect(m.servers).toHaveLength(0)
})

test('对方拒绝授权：显示原因与 "重新开始"，不留下连接 @mock', async ({ page, backend, loginAs }) => {
  const m = installPersonalMcp(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  const drawer = await openWizard(page, '在线文档', 'https://docs.example.com/oauth/deny/mcp')
  const popupP = page.waitForEvent('popup')
  await drawer.locator('[data-action="my-mcp-authorize"]').click()
  const popup = await popupP
  await expect(popup.locator('[data-zk="my-mcp-callback-failed"]')).toContainText('你在对方页面没有同意授权', {
    timeout: 15_000,
  })
  const auth = drawer.locator('[data-zk="my-mcp-auth"]')
  await expect(auth).toHaveAttribute('data-phase', 'failed', { timeout: 10_000 })
  await expect(auth).toContainText('你在对方页面没有同意授权')
  await expect(auth.locator('[data-action="my-mcp-auth-restart"]')).toBeVisible()
  await shot(page, 'oauth-06-denied')
  await popup.close()
  expect(m.servers).toHaveLength(0)
})

test('不支持自动登记：展开高级选项、显示回调地址，填 Client ID 后走授权 @mock', async ({ page, backend, loginAs }) => {
  installPersonalMcp(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  const drawer = await openWizard(page, '项目管理', 'https://pm.example.com/oauth/noreg/mcp')
  await expect(drawer.locator('[data-zk="my-mcp-need-client"]')).toContainText('这个服务需要先在对方后台登记应用')
  await expect(drawer.locator('[data-zk="my-mcp-callback-url"]')).toContainText(
    'https://paas.example.com/federation/mcp-callback',
  )
  await shot(page, 'oauth-07-need-client-id')
  await drawer.locator('[data-field="clientId"]').fill('my-client')
  await drawer.locator('[data-action="my-mcp-connect"]').click()
  await expect(drawer.locator('[data-zk="my-mcp-need-auth"]')).toBeVisible()
  expect(backend.callsOf('platform.federation.mine.connect').at(-1)?.args).toMatchObject({ clientId: 'my-client' })
})

test('授权过期：卡片 "需要重新授权"；从助理链接直达后重新授权恢复 @mock', async ({ page, backend, crm, loginAs }) => {
  const m = installPersonalMcp(backend)
  const s = seedPersonalMcp(m, crm.users.sales1.id, {
    title: '在线文档',
    url: 'https://docs.example.com/mcp',
    token: '',
    authKind: 'oauth',
    needsReauth: true,
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto(`/me/mcp-connections?reauthorize=${s.id}`)
  const card = page.locator('[data-zk="my-mcp-server"]')
  await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('需要重新授权', { timeout: 15_000 })
  await expect(card.locator('[data-zk="my-mcp-reauth"]')).toContainText('助理需要你重新授权这个连接')
  expect(await card.innerText()).not.toMatch(TECH)
  await shot(page, 'oauth-08-reauth-card')
  const popupP = page.waitForEvent('popup')
  await card.locator('[data-action="my-mcp-reauthorize"]').click()
  const popup = await popupP
  await popup.waitForEvent('close', { timeout: 15_000 })
  await expect(page.locator('.ant-message')).toContainText('已重新授权')
  await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('可用 · 2 个工具')
  expect(m.servers).toHaveLength(1)
  expect(m.servers[0]?.needsReauth).toBe(false)
})

test('手机宽度与深色模式：向导与重新授权卡片可用 @mock', async ({ page, backend, crm, loginAs }) => {
  const m = installPersonalMcp(backend)
  seedPersonalMcp(m, crm.users.sales1.id, {
    title: '在线文档',
    url: 'https://docs.example.com/mcp',
    token: '',
    authKind: 'oauth',
    needsReauth: true,
  })
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/me/mcp-connections')
  await expect(page.locator('[data-zk="my-mcp-reauth"]')).toBeVisible({ timeout: 15_000 })
  await shot(page, 'oauth-09-mobile-dark-card', true)
  await page.locator('[data-action="my-mcp-add"]').first().click()
  const drawer = page.getByRole('dialog').filter({ has: page.locator('[data-field="title"]') })
  await drawer.locator('[data-field="title"]').fill('项目管理')
  await drawer.locator('[data-field="url"]').fill('https://pm.example.com/oauth/mcp')
  await drawer.locator('[data-action="my-mcp-connect"]').click()
  await expect(drawer.locator('[data-zk="my-mcp-need-auth"]')).toBeVisible()
  const box = await drawer.boundingBox()
  expect(box?.width ?? 0).toBeGreaterThan(370)
  await shot(page, 'oauth-10-mobile-dark-wizard')
})
