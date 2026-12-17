// 待我处理与助理等待通知（真实后端 + 测试替身模型 fakellm，ADR-244～247）：
// 员工交代一件事 → 助理调用 ask_user 提问进入等待 → 立即出现 "助理在等你" 站内通知（业务化标题）→
// 点通知回到对话并定位到提问卡片（?task=）→ 新对话页顶栏 "N 件待我处理" 打开抽屉 → /todo 顶部 "助理在等你" 分组。

import { join } from 'node:path'
import type { Page } from '@playwright/test'
import { FAKELLM_API_KEY } from '../../support/global-setup.ts'
import { expect, PASSWORDS, realTest as test } from '../../support/real.ts'

const shot = (page: Page, name: string) =>
  page.screenshot({ path: join(process.env.ZEOKEEL_E2E_SHOTS_DIR ?? test.info().outputDir, `${name}.png`) })

async function fakellm(path: string, init?: RequestInit): Promise<Response> {
  const base = process.env.ZEOKEEL_E2E_FAKELLM_URL
  if (!base) throw new Error('未启动 fakellm')
  return fetch(`${base}${path}`, init)
}

test('助理提问 → 站内通知直达提问卡片 → 待我处理抽屉与 /todo 分组 @real', async ({ page, world, loginAs }) => {
  test.skip(!process.env.ZEOKEEL_E2E_FAKELLM_URL, '没有 fakellm（需要 globalSetup 启动的部署）')
  test.setTimeout(180_000)
  for (const [key, value] of Object.entries({
    'assistant.provider': 'openai_compatible',
    'assistant.base_url': `${process.env.ZEOKEEL_E2E_FAKELLM_URL}/v1`,
    'assistant.api_key': FAKELLM_API_KEY,
    'assistant.model': 'fakellm',
  })) {
    await world.admin.confirmAndCall('platform.settings.update', { key, value })
  }
  await expect
    .poll(async () => (await world.admin.call('platform.assistant.status')).body.configured, { timeout: 30_000 })
    .toBe(true)
  await fakellm('/_fakellm/reset', { method: 'POST' })
  await fakellm('/_fakellm/script', {
    method: 'POST',
    body: JSON.stringify({
      cases: [
        {
          name: 'ask',
          match: '汇总本周回款',
          turns: [
            {
              toolCalls: [
                {
                  id: 'a1',
                  name: 'ask_user',
                  arguments: {
                    questions: [{ id: 'q1', text: '按客户还是按日期汇总？', options: ['按客户', '按日期'] }],
                  },
                },
              ],
            },
          ],
        },
      ],
    }),
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1', PASSWORDS.sales1)
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('帮我汇总本周回款')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('按客户还是按日期汇总？', { timeout: 60_000 })
  await expect(page).toHaveURL(/\/assistant\/c\//)
  const conversation = new URL(page.url()).pathname.split('/').pop() ?? ''

  // 站内通知：业务化标题，点开回到对话并定位到提问卡片
  await page.goto('/me/notifications')
  const note = page.getByRole('link', { name: /助理在问你：按客户还是按日期汇总？/ })
  await expect(note).toBeVisible({ timeout: 30_000 })
  await expect(note).toHaveAttribute('href', new RegExp(`/assistant/c/${conversation}\\?task=`))
  await shot(page, 'real-pending-01-notification')
  await note.click()
  await expect(page).toHaveURL(/\?task=/)
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('按客户还是按日期汇总？')
  await page.waitForTimeout(500)
  await shot(page, 'real-pending-02-focused-card')

  // 顶栏 "N 件待我处理" → 抽屉（助理在等你）
  const pill = page.locator('[data-zk="ai-pending-pill"]')
  await expect(pill.locator('[data-zk="ai-pending-count"]')).toHaveText(/^\d+$/, { timeout: 40_000 })
  await pill.click()
  const drawer = page.getByRole('dialog', { name: '待我处理' })
  await expect(drawer.locator('[data-zk="pending-assistant-item"]')).toContainText('助理在问你')
  await expect(drawer).not.toContainText('platform.')
  await page.waitForTimeout(400)
  await shot(page, 'real-pending-03-drawer')
  await drawer.locator('[data-action="pending-view-all"]').click()

  // /todo：顶部 "助理在等你"
  await expect(page).toHaveURL(/\/todo$/)
  await expect(page.locator('[data-zk="todo-pending"]')).toContainText('助理在问你：按客户还是按日期汇总？')
  await shot(page, 'real-pending-04-todo')
})
