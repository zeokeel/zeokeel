// 多模型（第 21.15 节，ADR-279、ADR-280、ADR-491）："模型与用途" 页只有默认渠道与默认模型时是一张渠道卡片、一行模型；
// 在默认渠道下添加便宜模型 → 测试连接 → 出现 "按用途选用" → 定时任务指定便宜模型、开启轻任务自动 → 保存；
// 未定价模型显示 "还没有价目" 与 "设置价目"；设为默认后默认标记换到该模型。员工侧没有模型选择。
import type { Page } from '@playwright/test'
import { installAiModels } from '../../mock/aiModels.ts'
import { installWebTools } from '../../mock/webTools.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

test('管理员添加便宜模型并按用途选用 @mock', async ({ page, backend, loginAs }) => {
  const st = installAiModels(backend)
  installWebTools(backend)
  backend.on('platform.system.status', {
    allowed: (u) => u.role === 'admin',
    handler: () => ({
      version: 'e2e-mock',
      checkedAt: new Date().toISOString(),
      instances: [],
      database: { serverVersion: '19.0', schemaVersion: 1 },
      jobs: [],
      assistant: { enabled: true, configured: true, tokensToday: 1200, maxTokensPerDay: 200000 },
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
  await page.goto('/admin/ai')
  const card = page.locator('[data-zk="ai-models"]')
  await expect(card).toBeVisible({ timeout: 15_000 })
  const dialog = page.locator('.ant-modal')
  // 只有默认渠道与默认模型：一张卡片、一行模型，没有按用途选用
  await expect(card).toHaveAttribute('data-count', '1')
  await expect(card).toContainText('目前所有 AI 功能都使用默认模型')
  await expect(page.locator('[data-zk="ai-channel"]')).toHaveCount(1)
  await expect(page.locator('[data-zk="ai-model-row"]')).toHaveCount(1)
  await expect(page.locator('[data-zk="ai-model-routing"]')).toHaveCount(0)
  // 默认模型的 "支持读图"（ADR-430）在默认模型的 "编辑" 里：未设置时按模型名推断（qwen-max 不能读图）
  await page.locator('[data-zk="ai-model-row"][data-default="true"] [data-action="ai-model-edit"]').click()
  await expect(dialog).toContainText('这是默认模型')
  await expect(page.locator('#aim-vision')).toHaveAttribute('aria-checked', 'false')
  await expect(page.locator('#aim-model')).toHaveValue('qwen-max')
  await page.locator('.ant-modal-footer').getByRole('button', { name: '取消' }).click()
  await expect(dialog).toBeHidden()
  await card.scrollIntoViewIfNeeded()
  await shot(page, '01-single-model', true)

  // 在默认渠道下添加模型（只填名称与模型名，接入方式取渠道）：必填校验 → 测试连接 → 保存
  await page.locator('[data-zk="ai-channel"][data-default="true"] [data-action="ai-model-add"]').click()
  await expect(dialog).toContainText('在 "默认渠道" 下添加模型')
  await expect(dialog.locator('#aim-apiKey')).toHaveCount(0)
  await page.locator('[data-action="ai-model-dialog-save"]').click()
  await expect(dialog).toContainText('请填写')
  await page.locator('#aim-title').fill('快速')
  await page.locator('#aim-model').fill('qwen-turbo')
  // 支持读图（ADR-430）：按模型名推断，文本模型默认关闭；换成视觉模型自动打开
  await expect(page.locator('#aim-vision')).toHaveAttribute('aria-checked', 'false')
  await page.locator('#aim-model').fill('qwen-vl-max')
  await expect(page.locator('#aim-vision')).toHaveAttribute('aria-checked', 'true')
  await page.locator('#aim-model').fill('qwen-turbo')
  await expect(page.locator('#aim-vision')).toHaveAttribute('aria-checked', 'false')
  await page.locator('[data-action="ai-model-dialog-test"]').click()
  await expect(dialog.locator('[data-zk="ai-test-result"]')).toHaveAttribute('data-ok', 'true')
  expect(st.tests.at(-1)).toEqual({ model: 'qwen-turbo', params: null })
  await shot(page, '02-add-model-dialog')
  await page.locator('[data-action="ai-model-dialog-save"]').click()
  await expect(dialog).toBeHidden()
  expect(st.models).toHaveLength(2)
  expect(st.models[1]?.vision).toBe(false)
  expect(st.models[1]?.channelKey).toBe('default')

  // 两个模型：列表、未定价提示、按用途选用
  await expect(card).toHaveAttribute('data-count', '2')
  const rows = page.locator('[data-zk="ai-model-row"]')
  await expect(rows).toHaveCount(2)
  const cheap = rows.filter({ hasText: '快速' })
  await expect(cheap.locator('[data-zk="ai-model-price"]')).toContainText('还没有价目')
  await expect(cheap.locator('[data-action="ai-model-set-price"]')).toHaveText('设置价目')
  await expect(page.locator('[data-zk="ai-model-routing"]')).toBeVisible()
  // 密钥不出现在页面上
  await expect(page.locator('body')).not.toContainText('sk-cheap-1')

  // 定时任务用便宜模型 + 轻任务自动
  await page.locator('[data-zk="ai-route-routine"]').click()
  await page.locator('.ant-select-dropdown:visible').getByTitle('快速').click()
  await page.locator('[data-action="ai-light-auto"]').click()
  await page.locator('[data-action="ai-routes-save"]').click()
  await expect(page.locator('[data-action="ai-routes-save"]')).toBeDisabled()
  expect(st.routes).toEqual({ routine: 'm00000001' })
  expect(st.lightAuto).toBe(true)
  await expect(cheap.locator('[data-zk="ai-model-used-for"]')).toContainText('定时任务')

  // 测试已保存的模型：带 modelKey、不带密钥
  await cheap.locator('[data-action="ai-model-test"]').click()
  await expect(cheap.locator('[data-zk="ai-test-result"]')).toHaveAttribute('data-ok', 'true')
  expect(st.tests.at(-1)).toEqual({ modelKey: 'm00000001' })
  await card.scrollIntoViewIfNeeded()
  await shot(page, '03-models-and-routing', true)

  // 编辑：只有名称、模型名与参数，没有密钥字段
  await cheap.locator('[data-action="ai-model-edit"]').click()
  await expect(dialog).toContainText('编辑模型')
  await expect(page.locator('#aim-title')).toHaveValue('快速')
  await expect(dialog.locator('#aim-apiKey')).toHaveCount(0)
  await page.locator('.ant-modal-footer').getByRole('button', { name: '取消' }).click()
  await expect(dialog).toBeHidden()

  // 设为默认：默认标记换到 qwen-turbo
  await cheap.locator('[data-action="ai-model-make-default"]').click()
  await page.locator('[data-action="ai-model-make-default-ok"]').click()
  await expect(page.locator('[data-zk="ai-model-row"][data-default="true"]')).toContainText('qwen-turbo')
  expect(st.models.find((m) => m.key === 'default')?.model).toBe('qwen-turbo')
  await shot(page, '04-after-make-default', true)
})
