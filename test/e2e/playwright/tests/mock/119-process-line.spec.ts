// 对话的处理过程与停止（第 21.3.4.6 节，ADR-367、368，修 r6 走查 B6、U5）：
// 员工：助理在等确认时输入框仍有停止键（"放弃这件事"），Esc 不误停；点停止后任务结束、卡片不再等待；
//       被停止的回答末尾有操作栏与 "继续"，点 "继续" 发出一条接着做的消息。手机端在等确认时同样能停止。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png` })
}

test('员工：等确认时可以放弃这件事；停止后有 "继续" @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  const input = page.locator('[data-zk="assistant-input"]')
  await input.fill('帮我新建客户华东精密')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="confirm-inline-head"]')).toContainText('新建客户', { timeout: 15_000 })

  // 等确认：停止键仍在，提示是 "放弃这件事"；Esc 不会误停
  const stop = page.locator('[data-action="assistant-stop"]')
  await expect(stop).toBeVisible()
  await expect(stop).toHaveAttribute('title', /放弃这件事/)
  await input.focus()
  await page.keyboard.press('Escape')
  await page.waitForTimeout(300)
  expect(backend.callsOf('platform.agent.task.cancel')).toHaveLength(0)
  await shot(page, 'r6fix3-01-waiting-stop-1440')

  await stop.click()
  await expect.poll(() => backend.callsOf('platform.agent.task.cancel').length).toBe(1)
  // 卡片收起为 "没有处理，这件事已停止"，不说 "助理继续中"
  await expect(page.locator('[data-zk="assistant-waiting-resolved"]')).toHaveAttribute('data-abandoned', 'true')
  await expect(page.locator('[data-zk="chat-entries"]')).not.toContainText('助理继续中')
  await expect(stop).toHaveCount(0)

  // 停止后：操作栏 + "继续"（没有回答文字时不显示复制）
  const cont = page.locator('[data-action="msg-continue"]')
  await expect(cont).toBeVisible()
  await shot(page, 'r6fix3-02-stopped-continue-1440')
  await cont.click()
  await expect(page.locator('[data-zk="chat-user"]').last()).toContainText('继续刚才被停止的任务')
})

test('手机端：等确认时也能停止，停止后可继续 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 375, height: 760 })
  await loginAs('sales1')
  await page.goto('/m/assistant/new')
  await page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])').fill('帮我新建客户华东精密')
  await page.locator('[data-action="m-assistant-send"]').click()
  const stop = page.locator('[data-action="m-assistant-stop"]')
  await expect(stop).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('[data-zk="m-assistant-waiting"]')).toBeVisible({ timeout: 15_000 })
  await shot(page, 'r6fix3-03-mobile-waiting-375')
  await stop.click()
  await expect.poll(() => backend.callsOf('platform.agent.task.cancel').length).toBe(1)
  await expect(page.locator('body')).toContainText('没有处理，这件事已停止')
  await expect(page.locator('body')).not.toContainText('助理继续中')
  await expect(page.locator('[data-action="msg-continue"]')).toBeVisible()
  await shot(page, 'r6fix3-04-mobile-stopped-375')
})
