// 助理调用连接器（第 23.5.3 节，ADR-401～404）：
// 员工：对话里"需要连接"卡片 → 授权弹窗（二维码 + 链接 + 倒计时）→ 员工在手机上确认 → 卡片收起、助理自动继续；
// "这次不用" → 助理说明做不了；公司没开通 → 只有说明，没有按钮；钉钉这类公司没开通访问 → 弹窗里"通知管理员"。
// 手机宽度 375 + 深色、移动端 H5 卡片只给按钮。员工侧不出现技术词。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { installConnectors } from '../../mock/connectors.ts'
import { installWechat } from '../../mock/wechat.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR
const TECH = /token|OAuth|scope|\bCLI\b|\bMCP\b|connector_|platform\./i

async function shot(page: Page, name: string, fullPage = false) {
  if (!SHOTS) return
  await animationsSettled(page)
  await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

async function ask(page: Page, text: string) {
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill(text)
  await page.locator('[data-action="assistant-send"]').click()
}

async function noHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
}

test('1440：需要连接卡片 → 授权弹窗 → 确认后自动继续 @mock', async ({ page, context, backend, crm, loginAs }) => {
  await installAssistant(backend, context)
  const m = installConnectors(backend)
  installWechat(backend)
  m.grants.set('demo', [{ subjectType: 'all', label: '全员' }])
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await ask(page, '看看我的演示待办')
  const card = page.locator('[data-zk="connector-connect-card"]')
  await expect(card).toContainText('需要连接演示连接器', { timeout: 15_000 })
  await expect(card).toContainText('授权后助理会自动继续')
  await expect(card.locator('[data-action="connector-connect-skip"]')).toHaveText('这次不用')
  expect(await card.innerText()).not.toMatch(TECH)
  await shot(page, 'r7cli-01-connect-card-1440')

  await card.locator('[data-action="connector-connect-authorize"]').click()
  const auth = page.locator('[data-zk="connector-auth-modal"]')
  await expect(auth).toContainText('https://auth.demo.example/device', { timeout: 10_000 })
  await expect(auth.locator('[data-zk="connector-auth-qr"]')).toBeVisible()
  await expect(auth).toContainText('后过期')
  await shot(page, 'r7cli-02-auth-modal-1440')

  m.approve(crm.users.sales1.id, 'demo')
  await expect(auth.locator('[data-zk="connector-auth"][data-status="done"]')).toBeVisible({ timeout: 10_000 })
  await expect(auth).toBeHidden({ timeout: 10_000 })
  await expect(page.locator('[data-zk="connector-connect-card"][data-answered="true"]')).toContainText(
    '已连接演示连接器',
  )
  await expect(page.getByText('你有 2 条待办')).toBeVisible({ timeout: 10_000 })
  await shot(page, 'r7cli-03-continued-1440', true)
})

test('这次不用 → 助理说明；公司没开通 → 只有说明没有按钮 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  await installAssistant(backend, context)
  const m = installConnectors(backend)
  installWechat(backend)
  m.grants.set('demo', [{ subjectType: 'all', label: '全员' }])
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await ask(page, '看看我的演示待办')
  const card = page.locator('[data-zk="connector-connect-card"]')
  await card.locator('[data-action="connector-connect-skip"]').click()
  await expect(page.locator('[data-zk="connector-connect-card"][data-choice="skipped"]')).toBeVisible()
  await expect(page.getByText('这次不用演示连接器。我看不到你的待办')).toBeVisible({ timeout: 10_000 })

  await ask(page, '用企业连接器查一下文档')
  const notice = page.locator('[data-zk="connector-step-notice"][data-kind="not_enabled"]')
  await expect(notice).toContainText('公司还没有开通演示企业连接器，需要管理员开通后助理才能使用', { timeout: 15_000 })
  await expect(notice.locator('button, a')).toHaveCount(0)
  await shot(page, 'r7cli-04-not-enabled-1440')
})

test('公司没开通访问：授权弹窗给"通知管理员"，重复点不重复发 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  const m = installConnectors(backend)
  installWechat(backend)
  m.grants.set('demo', [{ subjectType: 'all', label: '全员' }])
  m.orgDisabled.add('demo')
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await ask(page, '看看我的演示待办')
  await page.locator('[data-action="connector-connect-authorize"]').click()
  const panel = page.locator('[data-zk="connector-auth"][data-status="org_disabled"]')
  await expect(panel).toContainText('公司还没有开通演示连接器', { timeout: 10_000 })
  expect(await panel.innerText()).not.toMatch(TECH)
  await shot(page, 'r7cli-05-org-disabled')
  await panel.locator('[data-action="connector-notify-admin"]').click()
  await expect(panel).toContainText('已通知管理员')
  expect(m.notified).toHaveLength(1)
})

test('375 深色：卡片不溢出、授权弹窗只给按钮；移动端 H5 卡片 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  const m = installConnectors(backend)
  installWechat(backend)
  m.grants.set('demo', [{ subjectType: 'all', label: '全员' }])
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/assistant?desktop=1')
  await page.locator('[data-zk="assistant-input"]').fill('看看我的演示待办')
  await page.locator('[data-action="assistant-send"]').click()
  const card = page.locator('[data-zk="connector-connect-card"]')
  await expect(card).toBeVisible({ timeout: 15_000 })
  await noHorizontalScroll(page)
  await shot(page, 'r7cli-06-card-375-dark')
  await card.locator('[data-action="connector-connect-authorize"]').click()
  const auth = page.locator('[data-zk="connector-auth-modal"]')
  await expect(auth.locator('[data-action="connector-auth-open"]')).toBeVisible({ timeout: 10_000 })
  await expect(auth.locator('[data-zk="connector-auth-qr"]')).toHaveCount(0)
  await shot(page, 'r7cli-07-auth-375-dark')
  await page.locator('[data-action="connector-auth-cancel"]').click()

  // 移动端 H5
  await page.goto('/m/assistant/new')
  await page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])').fill('再看看我的演示待办')
  await page.locator('[data-action="m-assistant-send"]').click()
  const mcard = page.locator('[data-zk="m-connect-card"]')
  await expect(mcard).toContainText('需要连接演示连接器', { timeout: 15_000 })
  await noHorizontalScroll(page)
  await mcard.locator('[data-action="m-connect-authorize"]').click()
  await expect(mcard.locator('[data-action="m-connect-open"]')).toBeVisible()
  await expect(mcard.locator('[data-zk="m-connect-waiting"]')).toBeVisible()
  await shot(page, 'r7cli-08-mobile-h5')
  m.approve(crm.users.sales1.id, 'demo')
  await expect(page.locator('[data-zk="m-connect-card"][data-answered="true"]')).toContainText('已连接演示连接器', {
    timeout: 10_000,
  })
})
