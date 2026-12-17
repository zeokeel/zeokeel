// 助理人设与记忆（真实后端 + 测试替身模型 fakellm，第 21.14 节，ADR-256～259）：
// 员工改助理名字 → 首屏用新名字问候 → "我负责华东区" → 助理调用 memory_save，对话出现 "已记住" →
// 新对话问 "我负责哪个区" → 平台把这条记忆注入系统提示（fakellm 记录的请求里能看到）→ 回答 → "助理记得什么" 页可见。
// 说明：fakellm 是脚本化的测试替身模型，回答由剧本给出；本用例验证的是平台侧"保存—检索—注入"链路。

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

interface RecordedRequest {
  case?: string
  messages: Array<{ role: string; content: string }>
  tools?: string[]
}

test('告诉助理我负责华东区 → 新对话问我负责哪个区能答出 @real', async ({ page, world, loginAs }) => {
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
          name: 'remember',
          match: '我负责华东区',
          turns: [
            { toolCalls: [{ id: 'm1', name: 'memory_save', arguments: { content: '我负责华东区', kind: 'fact' } }] },
            { text: '好的，我记住了：你负责华东区。' },
          ],
        },
        { name: 'recall', match: '我负责哪个区', turns: [{ text: '你负责华东区。' }] },
      ],
    }),
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1', PASSWORDS.sales1)
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="assistant-empty"]')).toBeVisible({ timeout: 20_000 })

  // 1) 给助理起名字
  await page.locator('[data-action="assistant-settings-open"]').click()
  const drawer = page.locator('.zk-assistant-settings')
  await drawer.locator('[data-zk="assistant-name-input"]').fill('阿福')
  await drawer.locator('[data-action="assistant-avatar-pick"][data-avatar="robot"]').click()
  await shot(page, 'real-persona-01-settings')
  await drawer.locator('[data-action="assistant-settings-save"]').click()
  await expect(page.locator('[data-zk="ai-agent-intro"]')).toContainText('我是阿福')
  await shot(page, 'real-persona-02-home')

  // 2) 告诉助理：我负责华东区 → 已记住
  await page.locator('[data-zk="assistant-input"]').fill('我负责华东区，帮我记一下')
  await page.locator('[data-action="assistant-send"]').click()
  const saved = page.locator('[data-zk="chat-memory-saved"]')
  await expect(saved).toContainText('已记住：我负责华东区', { timeout: 60_000 })
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('好的，我记住了', { timeout: 60_000 })
  await shot(page, 'real-persona-03-saved')

  // 3) 新对话：问我负责哪个区
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('我负责哪个区？')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('你负责华东区', { timeout: 60_000 })
  await shot(page, 'real-persona-04-recall')

  // 平台侧：第二次对话的模型请求里注入了这条记忆与助理名字（测试替身模型不看提示词，这里直接核对请求）
  const reqs = (await (await fakellm('/_fakellm/requests')).json()) as RecordedRequest[]
  const recall = reqs.find((r) => r.case === 'recall')
  expect(recall, 'fakellm 应收到 "我负责哪个区" 的请求').toBeTruthy()
  const prompt = (recall?.messages ?? []).map((m) => m.content).join('\n')
  expect(prompt).toContain('我负责华东区')
  expect(prompt).toContain('阿福')
  expect(recall?.tools ?? []).toContain('memory_save')

  // 4) 助理记得什么
  await page.goto('/assistant/memory')
  await expect(page.locator('[data-zk="assistant-memory-row"]').filter({ hasText: '我负责华东区' })).toBeVisible()
  await shot(page, 'real-persona-05-memory-page')
})
