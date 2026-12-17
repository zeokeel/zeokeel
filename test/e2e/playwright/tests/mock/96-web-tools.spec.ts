// 助理联网搜索与网页读取（第 21.8.6 节，ADR-271～274）：
// 管理员在 "AI 模型" 页配置 SearXNG → 测试搜索（失败有原因、成功列出结果）→ 保存后状态变为 "搜索可用"；网页读取说明不限地址。
// 员工在对话里问差旅住宿标准 → 步骤显示 "搜索：…（2 条结果）" 与 "读取网页：标题"，展开可看到来源链接。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { installWebTools } from '../../mock/webTools.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

test('管理员配置联网搜索：测试失败 → 改地址测试成功 → 保存 @mock', async ({ page, backend, loginAs }) => {
  const web = installWebTools(backend)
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
  const card = page.locator('[data-zk="web-tools"]')
  await expect(card).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('[data-zk="web-tools-status"]')).toHaveAttribute('data-status', 'off')
  await expect(page.locator('[data-zk="web-fetch-warn"]')).toContainText('包括内网系统')

  await page.locator('[data-action="web-search-enabled"]').click()
  await page.locator('[data-zk="web-search-provider"]').click()
  // 下拉展开动画结束后再点选项（高负载下动画中的点击曾落空，选择没有生效）
  await animationsSettled(page)
  await page.getByTitle('SearXNG（自建，适合内网部署）').click()
  // 没填地址就测试：就地提示
  await page.locator('[data-action="web-search-test"]').click()
  await expect(card).toContainText('请填写')
  await page.locator('[data-zk="web-search-endpoint"]').fill('http://down.intra')
  await page.locator('[data-action="web-search-test"]').click()
  const result = page.locator('[data-zk="web-search-test-result"]')
  await expect(result).toHaveAttribute('data-ok', 'false')
  await expect(result).toContainText('连不上搜索服务')

  await page.locator('[data-zk="web-search-endpoint"]').fill('http://searxng.intra:8080')
  await page.locator('[data-zk="web-search-test-query"]').fill('差旅住宿标准')
  await page.locator('[data-action="web-search-test"]').click()
  await expect(result).toHaveAttribute('data-ok', 'true')
  await expect(result).toContainText('搜索成功，前 2 条结果')
  await expect(result.locator('a').first()).toHaveAttribute('href', 'http://policy.intra/travel')
  await card.scrollIntoViewIfNeeded()
  await shot(page, '01-admin-web-tools-test', true)

  await page.locator('[data-action="web-tools-save"]').click()
  await expect(page.locator('[data-zk="web-tools-status"]')).toHaveAttribute('data-status', 'ready')
  expect(web.search).toMatchObject({ enabled: true, provider: 'searxng', endpoint: 'http://searxng.intra:8080' })

  // 换成 Bing：需要 API Key，未设置时不能保存
  await page.locator('[data-zk="web-search-provider"]').click()
  await animationsSettled(page)
  await page.getByTitle('Bing 搜索').click()
  await expect(card).toContainText('未设置')
  await page.locator('[data-action="web-tools-save"]').click()
  await expect(card).toContainText('这个搜索服务需要 API Key')
  await page.locator('[data-zk="web-search-api-key"]').fill('sk-bing-1')
  await page.locator('[data-action="web-tools-save"]').click()
  await expect(card).toContainText('已设置（留空保持不变）')
  expect(web.apiKey).toBe('sk-bing-1')
  await expect(page.locator('[data-zk="web-search-api-key"]')).toHaveValue('')
  await shot(page, '02-admin-web-tools-bing-key-set', true)
})

test('员工对话：搜索与读取网页的步骤显示条数、标题与来源 @mock', async ({ page, context, backend, loginAs }) => {
  installWebTools(backend)
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('查一下差旅住宿标准')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="chat-assistant"]').last()).toContainText('每晚 500 元', { timeout: 15_000 })
  // 读过搜索结果后任务标记外部内容（对话中有说明，不打断处理过程，ADR-367）：逐组展开
  const toggles = page.locator('[data-action="assistant-process-toggle"]')
  for (let i = 0; i < (await toggles.count()); i++) await toggles.nth(i).click()
  const body = page.locator('[data-zk="chat-entries"]')
  await expect(body).toContainText('搜索：差旅住宿标准（2 条结果）')
  await expect(body).toContainText('读取网页：2026 年差旅住宿标准')
  await body.locator('[data-zk="chat-web-sources"] summary').click()
  const link = body.locator('[data-zk="chat-web-sources"] a').first()
  await expect(link).toHaveAttribute('href', 'http://policy.intra/travel')
  await expect(link).toHaveAttribute('target', '_blank')
  await shot(page, '03-chat-web-steps')
})
