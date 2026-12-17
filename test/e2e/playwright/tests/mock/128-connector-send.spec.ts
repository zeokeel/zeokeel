// 对外发送闸门 connector_send（第 23.5.4.2 节，ADR-405～408），员工视角走一遍对话里的完整流程：
// 助理把 3 条飞书消息合成一次提交 → 对话里一张批量确认卡（名单是姓名与群名、正文、差异、身份）→ 全部发送 → 进度 →
// 任务继续后结果卡留在对话里（失败原因 + 重试失败的）；会话内免确认命中时不出卡直接发送；375 深色与手机端。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { installConnectors } from '../../mock/connectors.ts'
import { installWechat } from '../../mock/wechat.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR
const TECH = /token|OAuth|scope|\bCLI\b|\bMCP\b|connector_|platform\.|ou_|oc_|--/i

async function shot(page: Page, name: string, fullPage = false) {
  if (!SHOTS) return
  await animationsSettled(page)
  await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

async function noHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
}

async function ask(page: Page, text: string, path = '/assistant') {
  await page.goto(path)
  await page.locator('[data-zk="assistant-input"]').fill(text)
  await page.locator('[data-action="assistant-send"]').click()
}

test('1440：一批 3 条一张卡 → 全部发送 → 进度 → 结果卡留在对话里，可重试失败的 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  installConnectors(backend)
  installWechat(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await ask(page, '通知大家评审改期')

  const card = page.locator('[data-zk="assistant-confirm-card"]')
  const batch = card.locator('[data-zk="batch-confirm"]')
  await expect(batch).toContainText('通过飞书发送 3 条消息', { timeout: 15_000 })
  await expect(batch.locator('[data-zk="batch-names"]')).toHaveText('张三、李四、产品评审群')
  await expect(batch).toContainText('以公司飞书应用的名义发送')
  await expect(batch).toContainText('其中 1 人的内容不同')
  await expect(batch.locator('[data-action="batch-approve"]')).toHaveText('全部发送')
  // 能力级"总是允许"不适用于对外发送
  await expect(card.locator('[data-action="assistant-always-allow"]')).toHaveCount(0)
  expect(await card.textContent()).not.toMatch(TECH)
  // 步骤：一行"通过飞书发送"，等你确认
  await expect(page.getByText('通过飞书发送').first()).toBeVisible()
  await shot(page, 'r7gate-01-card-1440')

  await batch.getByText('这次对话里，再发给这些人不用问我').click()
  await batch.locator('[data-action="batch-approve"]').click()
  await expect(batch.locator('[data-zk="batch-progress"]')).toContainText(/已发送 \d \/ 3/, { timeout: 10_000 })
  await shot(page, 'r7gate-02-progress-1440')

  // 执行完：任务继续，助理说明结果；结果卡不收起，列出失败原因并可重试
  await expect(page.getByText('已发送 2 条；李四没发出去')).toBeVisible({ timeout: 20_000 })
  const outcome = page.locator('[data-zk="assistant-batch-outcome"]')
  await expect(outcome).toContainText('处理结果')
  const result = outcome.locator('[data-zk="batch-result"]')
  await expect(result).toContainText('已发送 2 条，1 条没发出去')
  await expect(result.locator('[data-zk="batch-failed-list"]')).toContainText('李四：对方已离职，消息发不出去')
  await expect(page.locator('[data-zk="assistant-waiting-resolved"]')).toHaveCount(0)
  await shot(page, 'r7gate-03-result-1440', true)
  await result.locator('[data-action="batch-retry"]').click()
  await expect(outcome.locator('[data-zk="batch-result"]')).toContainText('3 条已发送', { timeout: 15_000 })
  await shot(page, 'r7gate-04-retried-1440')

  // 同一对话里再发给已允许的人：不出卡，直接发送
  await page.locator('[data-zk="assistant-input"]').fill('再提醒张三一下')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.getByText('按你在这次对话里的设置，已经直接提醒了张三。')).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('[data-zk="assistant-confirm-card"]')).toHaveCount(0)
  await shot(page, 'r7gate-05-ruled-1440')
})

test('不发送：卡片显示已取消，助理说明没有发送 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  await installAssistant(backend, context)
  installConnectors(backend)
  installWechat(backend)
  await loginAs('sales1')
  await ask(page, '通知大家评审改期')
  const batch = page.locator('[data-zk="assistant-confirm-card"] [data-zk="batch-confirm"]')
  await batch.locator('[data-action="batch-reject"]').click({ timeout: 15_000 })
  await expect(page.getByText('好的，这一批没有发送。')).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('[data-zk="assistant-batch-outcome"] [data-zk="batch-rejected"]')).toContainText(
    '已取消，没有发送',
  )
})

test('375 深色：卡片与结果不溢出；手机端 H5 去确认页处理，回到对话可查看结果 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  installConnectors(backend)
  installWechat(backend)
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await ask(page, '通知大家评审改期', '/assistant?desktop=1')
  const batch = page.locator('[data-zk="assistant-confirm-card"] [data-zk="batch-confirm"]')
  await expect(batch).toContainText('通过飞书发送 3 条消息', { timeout: 15_000 })
  await noHorizontalScroll(page)
  await shot(page, 'r7gate-06-card-375-dark')
  await batch.locator('[data-action="batch-approve"]').click()
  await expect(page.locator('[data-zk="assistant-batch-outcome"] [data-zk="batch-result"]')).toContainText(
    '1 条没发出去',
    { timeout: 20_000 },
  )
  await noHorizontalScroll(page)
  await shot(page, 'r7gate-07-result-375-dark', true)

  // 手机端 H5
  await page.goto('/m/assistant/new')
  await page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])').fill('通知大家评审改期')
  await page.locator('[data-action="m-assistant-send"]').click()
  await page.locator('[data-action="m-go-confirm"]').click({ timeout: 15_000 })
  const m = page.locator('[data-zk="batch-confirm"]')
  await expect(m).toContainText('通过飞书发送 3 条消息', { timeout: 15_000 })
  await noHorizontalScroll(page)
  await shot(page, 'r7gate-08-mobile-confirm')
  await m.locator('[data-action="batch-approve"]').click()
  await expect(m.locator('[data-zk="batch-result"]')).toContainText('1 条没发出去', { timeout: 20_000 })
  await page.goBack()
  await expect(page.locator('[data-action="m-batch-result"]')).toBeVisible({ timeout: 15_000 })
  await noHorizontalScroll(page)
  await shot(page, 'r7gate-09-mobile-thread')
})
