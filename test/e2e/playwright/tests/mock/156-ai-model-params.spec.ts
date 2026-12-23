// OpenAI Responses 协议与模型参数（第 21.15 节，ADR-520）：管理员添加 OpenAI Responses 渠道 → 在渠道下添加模型并填写模型参数
// （保留字段立即提示、改正后保存）→ 测试连接带上未保存的参数 → 编辑时参数还原。手机宽度不横向滚动。
import type { Page } from '@playwright/test'
import { installAiModels } from '../../mock/aiModels.ts'
import { installWebTools } from '../../mock/webTools.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png` })
}

test('管理员添加 OpenAI Responses 渠道并为模型填写模型参数 @mock', async ({ page, backend, loginAs }) => {
  const st = installAiModels(backend, { prices: [], priced: new Set() })
  installWebTools(backend)
  backend.on('platform.system.status', {
    allowed: (u) => u.role === 'admin',
    handler: () => ({
      version: 'e2e-mock',
      checkedAt: new Date().toISOString(),
      instances: [],
      database: { serverVersion: '19.0', schemaVersion: 1 },
      jobs: [],
      assistant: { enabled: true, configured: true, tokensToday: 0, maxTokensPerDay: 0 },
    }),
  })
  backend.on('platform.settings.get', () => ({
    settings: {
      'assistant.provider': 'openai_compatible',
      'assistant.base_url': 'https://llm.example.com/v1',
      'assistant.model': 'qwen-max',
      'assistant.api_key': '***',
    },
  }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/models')
  await expect(page.locator('[data-zk="ai-models"]')).toBeVisible({ timeout: 15_000 })
  const dialog = page.locator('.ant-modal')

  // 添加渠道：选 OpenAI Responses
  await page.locator('[data-action="ai-channel-add"]').click()
  await dialog.locator('[data-provider="openai_responses"]').click()
  await expect(dialog.locator('[data-provider="openai_responses"]')).toHaveAttribute('data-checked', 'true')
  await page.locator('#ach-title').fill('OpenAI')
  await page.locator('#ach-baseUrl').fill('https://api.openai.com/v1')
  await page.locator('#ach-apiKey').fill('sk-openai-1')
  await page.locator('[data-action="ai-channel-dialog-save"]').click()
  await expect(dialog).toBeHidden()
  expect(st.channels.at(-1)).toMatchObject({ title: 'OpenAI', provider: 'openai_responses' })
  const ch = page.locator('[data-zk="ai-channel"][data-key="c00000001"]')
  await expect(ch).toContainText('OpenAI Responses')

  // 在渠道下添加模型：模型参数
  await ch.locator('[data-action="ai-model-add"]').click()
  await page.locator('#aim-model').fill('gpt-5')
  const params = dialog.locator('[data-zk="ai-model-params"]')
  await params.locator('[data-action="ai-param-add"]').click()
  await params.locator('[data-field="paramKey"]').nth(0).fill('instructions')
  await params.locator('[data-field="paramValue"]').nth(0).fill('x')
  // Responses 协议的保留字段立即提示，保存被拦下
  await expect(params).toContainText('instructions 由平台填写')
  await page.locator('[data-action="ai-model-dialog-save"]').click()
  await expect(dialog).toBeVisible()
  await expect(params).toContainText('instructions 由平台填写')
  expect(st.models).toHaveLength(1)
  await params.locator('[data-field="paramKey"]').nth(0).fill('reasoning')
  await params.locator('[data-field="paramValue"]').nth(0).fill('{"effort":"low"}')
  await params.locator('[data-action="ai-param-add"]').click()
  await params.locator('[data-field="paramKey"]').nth(1).fill('temperature')
  await params.locator('[data-field="paramValue"]').nth(1).fill('0.7')
  await expect(params).not.toContainText('由平台填写')
  await shot(page, 'ai-model-params-dialog')
  await page.locator('[data-action="ai-model-dialog-save"]').click()
  await expect(dialog).toBeHidden()
  expect(st.models.at(-1)).toMatchObject({
    model: 'gpt-5',
    channelKey: 'c00000001',
    params: { reasoning: { effort: 'low' }, temperature: 0.7 },
  })

  // 编辑：参数还原；删掉一个后测试连接带上未保存的参数
  const row = ch.locator('[data-zk="ai-model-row"]')
  await row.locator('[data-action="ai-model-edit"]').click()
  await expect(params.locator('[data-field="paramKey"]')).toHaveCount(2)
  await expect(params.locator('[data-field="paramKey"]').nth(0)).toHaveValue('reasoning')
  await expect(params.locator('[data-field="paramValue"]').nth(0)).toHaveValue('{"effort":"low"}')
  await params.locator('[data-action="ai-param-remove"]').nth(1).click()
  await page.locator('[data-action="ai-model-dialog-test"]').click()
  await expect(dialog.locator('[data-zk="ai-test-result"]')).toHaveAttribute('data-ok', 'true')
  expect(st.tests.at(-1)).toMatchObject({ modelKey: 'm00000001', params: { reasoning: { effort: 'low' } } })

  // 手机宽度：不横向滚动
  await page.setViewportSize({ width: 390, height: 844 })
  const scroll = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect(scroll).toBeLessThanOrEqual(0)
})
