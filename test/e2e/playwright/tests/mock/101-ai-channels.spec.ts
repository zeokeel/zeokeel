// 渠道 → 渠道下的模型 → 模型价目（第 21.15 节，ADR-491）：管理员添加渠道（密钥不回显）→ 在渠道下添加模型（只填模型名）
// → 在模型行就地设置价目 → 价目显示在模型行上；渠道下有模型时不能删除渠道，模型删掉后可以删除。手机宽度不横向滚动。
import type { Page } from '@playwright/test'
import { installAiModels } from '../../mock/aiModels.ts'
import { installWebTools } from '../../mock/webTools.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

test('管理员添加渠道、在渠道下添加模型并就地设置价目 @mock', async ({ page, backend, loginAs }) => {
  const st = installAiModels(backend, {
    prices: [
      {
        modelId: 'qwen-max',
        inputPerMtok: 2.4,
        outputPerMtok: 9.6,
        currency: 'CNY',
        effectiveFrom: '2026-12-01T00:00:00Z',
        effectiveTo: null,
      },
    ],
    priced: new Set(),
  })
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
  await page.goto('/admin/models')
  const card = page.locator('[data-zk="ai-models"]')
  await expect(card).toBeVisible({ timeout: 15_000 })
  const dialog = page.locator('.ant-modal')

  // 默认渠道：默认模型显示当前价目
  const defRow = page.locator('[data-zk="ai-model-row"][data-default="true"]')
  await expect(defRow.locator('[data-zk="ai-model-price"]')).toContainText('输入 ¥2.40 / 输出 ¥9.60 每百万 tokens')
  await expect(defRow.locator('[data-action="ai-model-set-price"]')).toHaveText('改价')

  // 默认渠道的 "编辑渠道"：密钥只显示已设置，可测试连接
  await page.locator('[data-zk="ai-channel"][data-default="true"] [data-action="ai-channel-edit"]').click()
  await expect(dialog).toContainText('编辑默认渠道')
  await expect(dialog.locator('[data-zk="ai-key-set"]')).toBeVisible()
  await expect(dialog.locator('[data-field="baseUrl"]')).toHaveValue('https://llm.example.com/v1')
  await expect(page.locator('[data-action="ai-channel-save"]')).toBeDisabled()
  await page.locator('[data-action="ai-test"]').click()
  await expect(dialog.locator('[data-zk="ai-test-result"]')).toHaveAttribute('data-ok', 'true')
  await page.locator('.ant-modal-footer').getByRole('button', { name: '取消' }).click()
  await expect(dialog).toBeHidden()

  // 添加渠道：必填校验 → 填写 → 保存
  await page.locator('[data-action="ai-channel-add"]').click()
  await expect(dialog).toContainText('添加渠道')
  await page.locator('[data-action="ai-channel-dialog-save"]').click()
  await expect(dialog).toContainText('请填写')
  await page.locator('#ach-title').fill('DeepSeek')
  await page.locator('#ach-baseUrl').fill('https://api.deepseek.com/v1')
  await page.locator('#ach-apiKey').fill('sk-deepseek-1')
  await page.locator('[data-action="ai-channel-dialog-save"]').click()
  await expect(dialog).toBeHidden()
  expect(st.channels).toEqual([
    {
      key: 'c00000001',
      title: 'DeepSeek',
      provider: 'openai_compatible',
      baseUrl: 'https://api.deepseek.com/v1',
      apiKey: 'sk-deepseek-1',
    },
  ])
  const ds = page.locator('[data-zk="ai-channel"][data-key="c00000001"]')
  await expect(ds).toContainText('DeepSeek')
  await expect(ds).toContainText('https://api.deepseek.com/v1')
  await expect(ds).toContainText('密钥已设置')
  await expect(ds).toContainText('还没有模型')
  await expect(page.locator('body')).not.toContainText('sk-deepseek-1')

  // 在渠道下添加模型：只填名称与模型名；渠道里还没有模型时不能在对话框里测试
  await ds.locator('[data-action="ai-model-add"]').click()
  await expect(dialog).toContainText('在 "DeepSeek" 下添加模型')
  await expect(page.locator('[data-action="ai-model-dialog-test"]')).toBeDisabled()
  await page.locator('#aim-title').fill('便宜')
  await page.locator('#aim-model').fill('deepseek-chat')
  await page.locator('[data-action="ai-model-dialog-save"]').click()
  await expect(dialog).toBeHidden()
  expect(st.models.at(-1)).toMatchObject({ title: '便宜', model: 'deepseek-chat', channelKey: 'c00000001' })
  const row = ds.locator('[data-zk="ai-model-row"]')
  await expect(row).toHaveCount(1)
  await expect(row).toContainText('便宜')
  await expect(row).toContainText('deepseek-chat')
  await expect(row.locator('[data-zk="ai-model-price"]')).toContainText('还没有价目')
  // 渠道下有模型：删除渠道不可用并说明原因
  await expect(ds.locator('[data-action="ai-channel-remove"]')).toBeDisabled()
  await expect(ds).toContainText('渠道下还有模型，先删除这些模型')

  // 测试已保存的模型：带 modelKey
  await row.locator('[data-action="ai-model-test"]').click()
  await expect(row.locator('[data-zk="ai-test-result"]')).toHaveAttribute('data-ok', 'true')
  expect(st.tests.at(-1)).toEqual({ modelKey: 'm00000001' })

  // 就地设置价目：模型 ID 固定为该模型名
  await row.locator('[data-action="ai-model-set-price"]').click()
  const priceDialog = page.locator('[data-zk="price-dialog"]')
  await expect(priceDialog).toBeVisible()
  await expect(priceDialog.locator('[data-zk="price-model"]')).toHaveValue('deepseek-chat')
  await expect(priceDialog.locator('[data-zk="price-model"]')).toBeDisabled()
  await priceDialog.locator('[data-zk="price-input"]').fill('1')
  await priceDialog.locator('[data-zk="price-output"]').fill('2')
  await priceDialog.locator('[data-action="price-save"]').click()
  await expect(priceDialog).toBeHidden()
  expect(st.prices.at(-1)).toMatchObject({ modelId: 'deepseek-chat', inputPerMtok: 1, outputPerMtok: 2, currency: 'CNY' })
  await expect(row.locator('[data-zk="ai-model-price"]')).toContainText('输入 ¥1.00 / 输出 ¥2.00 每百万 tokens')
  await expect(row.locator('[data-action="ai-model-set-price"]')).toHaveText('改价')

  // 两个模型：出现按用途选用
  await expect(page.locator('[data-zk="ai-model-routing"]')).toBeVisible()
  await card.scrollIntoViewIfNeeded()
  await shot(page, 'models-channels', true)

  // 手机宽度：不横向滚动
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(ds).toBeVisible()
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
  expect(overflow).toBeLessThanOrEqual(0)
  await ds.scrollIntoViewIfNeeded()
  await shot(page, 'models-channels-phone')

  // 删除模型后可以删除渠道
  await page.setViewportSize({ width: 1440, height: 900 })
  await row.locator('[data-action="ai-model-remove"]').click()
  await page.locator('[data-action="ai-model-remove-ok"]').click()
  await expect(ds).toContainText('还没有模型')
  await expect(ds.locator('[data-action="ai-channel-remove"]')).toBeEnabled()
  await ds.locator('[data-action="ai-channel-remove"]').click()
  await page.locator('[data-action="ai-channel-remove-ok"]').click()
  await expect(page.locator('[data-zk="ai-channel"]')).toHaveCount(1)
  expect(st.channels).toEqual([])
})
