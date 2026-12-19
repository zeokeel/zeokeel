// 单个任务的上限与优雅收尾（第 20.3.7 节，ADR-307～310）：
// 员工：步骤较多的任务到达上限 → 对话里先看到阶段性结论，再看到业务说明与 "继续"（不出现 token 等术语）→ 点继续接着完成。
// 管理员："AI 模型" 页 "单个任务的上限（高级）" 卡片，默认不限花费，修改后批量保存。
import type { Locator, Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { installBudgetResume } from '../../mock/taskLimits.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

const field = (card: Locator, key: string) =>
  card.locator(`input[data-field="${key}"], [data-field="${key}"] input`).first()

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

test('员工：任务达到单次上限 → 阶段性结论 + 继续 → 完成 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  installBudgetResume(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('客户资料步骤较多：逐页核对所有客户的联系电话')
  await page.locator('[data-action="assistant-send"]').click()
  const card = page.locator('[data-zk="assistant-budget-card"]')
  await expect(card).toBeVisible({ timeout: 15_000 })
  const entries = page.locator('[data-zk="chat-entries"]')
  await expect(entries).toContainText('4 位缺少联系电话')
  await expect(card).toContainText('上面是目前的进展')
  await expect(entries).not.toContainText(/token/i)
  await expect(page.locator('[data-zk="assistant-blocked-card"]')).toHaveCount(0)
  await shot(page, '01-budget-stop-1440')
  await card.locator('[data-action="assistant-budget-continue"]').click()
  await expect(entries).toContainText('共 6 位缺少联系电话', { timeout: 15_000 })
  await shot(page, '02-budget-continued-1440')

  await page.setViewportSize({ width: 375, height: 812 })
  await page.reload()
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('共 6 位缺少联系电话', { timeout: 15_000 })
})

test('管理员：AI 模型页 "单个任务的上限（高级）" 默认值与保存 @mock', async ({ page, backend, loginAs }) => {
  const saved: Record<string, unknown> = {}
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
      ...saved,
    },
  }))
  backend.on('platform.settings.update', (a) => {
    Object.assign(saved, (a.values as Record<string, unknown>) ?? {})
    return { updated: Object.keys(saved) }
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/ai')
  const card = page.locator('[data-zk="task-limits-card"]')
  await expect(card).toBeVisible({ timeout: 15_000 })
  await expect(card).toContainText('单个任务最高花费')
  await expect(card).toContainText('等员工回答或确认的时间不算在内')
  await expect(field(card, 'agent.task.max_active_minutes')).toHaveValue('120')
  await expect(card.locator('[data-action="task-limits-save"]')).toBeDisabled()
  await field(card, 'agent.task.max_cost').fill('5')
  await field(card, 'agent.task.loop_repeat_limit').fill('30')
  await card.scrollIntoViewIfNeeded()
  await shot(page, '03-admin-task-limits', true)
  await card.locator('[data-action="task-limits-save"]').click()
  await expect.poll(() => saved['agent.task.loop_repeat_limit']).toBe(30)
  expect(saved['agent.task.max_cost']).toBe(5)
  // 上下文长度已移到 AI 模型页的模型表单（ADR-465），本卡片不再保存它
  expect(saved).not.toHaveProperty('assistant.context_window')
})
