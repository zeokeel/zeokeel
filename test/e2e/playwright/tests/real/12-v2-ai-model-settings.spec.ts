// 控制台 "AI 模型" 页（第 14.2.1 节，/admin/models；真实后端 + fakellm）：平台管理员在管理后台 "AI 助理" 分组找到
// "模型与计费"（ADR-421）→ 默认渠道 "编辑渠道" 填写 fakellm 地址与密钥 → 保存（人工确认）→ 默认模型 "编辑" 填模型名 →
// 测试连接成功 → 保存（人工确认）→ 密钥不回显（ADR-491）→
// AI 首页切到 "构建应用" 出现 "描述需求" 输入框（工作台已取消，ADR-440）。
//
// globalSetup 已启动 fakellm、开启 assistant.enabled（support/global-setup.ts；出站默认允许回环地址，ADR-027）。

import type { Page } from '@playwright/test'
import { ConfirmPanel, LoginPage } from '../../pages/index.ts'
import type { FakeLLMScript } from '../../support/fakes.ts'
import { FAKELLM_API_KEY } from '../../support/global-setup.ts'
import { expect, realTest as test } from '../../support/real.ts'

const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
const adminPass = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''

const MODEL = 'ai-settings-e2e'
const SCRIPT: FakeLLMScript = { cases: [{ name: 'ai-settings-probe', model: MODEL, turns: [{ text: 'pong' }] }] }

async function fakellm(path: string, init?: RequestInit): Promise<Response> {
  const base = process.env.ZEOKEEL_E2E_FAKELLM_URL
  if (!base) throw new Error('未启动 fakellm')
  return fetch(`${base}${path}`, init)
}

function watchErrors(page: Page): string[] {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.message))
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })
  return errors
}

test('AI 模型页：填写 fakellm → 测试连接 → 保存（确认）→ AI 首页构建模式出现描述需求 @real', async ({ page }) => {
  test.skip(!process.env.ZEOKEEL_E2E_FAKELLM_URL, '没有 fakellm（需要 globalSetup 启动的部署）')
  test.setTimeout(120_000)
  await fakellm('/_fakellm/reset', { method: 'POST' })
  const set = await fakellm('/_fakellm/script', { method: 'POST', body: JSON.stringify(SCRIPT) })
  expect(set.status, await set.text()).toBe(204)

  const errors = watchErrors(page)
  await new LoginPage(page).goto('/admin/system')
  await new LoginPage(page).login(adminUser, adminPass)

  // 管理后台侧栏平铺（ADR-490），"AI 助理" 分组标题下直接有 "模型与计费" 入口（ADR-421；旧地址 /admin/ai 跳转到 /admin/models）
  const navLink = page.getByRole('link', { name: '模型与计费' }).first()
  await expect(navLink).toBeVisible()
  await navLink.click()
  await expect(page).toHaveURL(/\/admin\/models$/)
  // "模型与计费" 统一外壳（ADR-421）：H1「模型与计费」+ 页签条（模型与用途是第一个页签），模型页内容在 [data-page="admin-ai"]
  const shell = page.locator('[data-zk="models-page"]')
  await expect(shell.getByRole('heading', { name: '模型与计费', level: 1 })).toBeVisible()
  await expect(shell.locator('[data-zk="models-tabs"] [data-tab="models"]')).toBeVisible()
  const root = page.locator('[data-page="admin-ai"]')
  await expect(root.locator('[data-zk="kpi"]').first()).toContainText('已启用')
  await expect(root.locator('[data-zk="ai-disabled"]')).toHaveCount(0)

  // 默认渠道（ADR-491）：OpenAI 兼容接口、fakellm 地址；密钥已设置过（其他用例）时先 "替换"；首次配置时对话框里一并填模型名
  // 两个对话框（渠道、确认）关闭动画期间同时在 DOM 中：按名称定位
  const dialog = page.getByRole('dialog', { name: '编辑默认渠道' })
  await root.locator('[data-zk="ai-channel"][data-default="true"] [data-action="ai-channel-edit"]').click()
  await expect(dialog).toContainText('编辑默认渠道')
  await dialog.locator('[data-provider="openai_compatible"]').click()
  await dialog.locator('[data-field="baseUrl"]').fill(`${process.env.ZEOKEEL_E2E_FAKELLM_URL}/v1`)
  const replace = dialog.locator('[data-action="ai-replace-key"]')
  if (await replace.isVisible()) await replace.click()
  await dialog.locator('input[data-field="apiKey"]').fill(FAKELLM_API_KEY)
  const firstModel = dialog.locator('[data-field="model"]')
  if (await firstModel.isVisible()) await firstModel.fill(MODEL)
  const confirm = page.getByRole('dialog', { name: '确认操作' })
  // 保存：一次批量更新，在确认对话框中确认
  await page.locator('[data-action="ai-channel-save"]').click()
  await expect(confirm).toBeVisible({ timeout: 15_000 })
  await new ConfirmPanel(page, confirm).approve()
  await expect(page.getByText('AI 模型设置已保存').first()).toBeVisible({ timeout: 15_000 })
  await expect(dialog).toBeHidden()

  // 默认模型：填模型名 → 测试连接（经出站客户端访问 fakellm，沿用刚保存的密钥）→ 有改动时保存并确认
  await root.locator('[data-zk="ai-model-row"][data-default="true"] [data-action="ai-model-edit"]').click()
  const modelDialog = page.locator('.ant-modal').filter({ has: page.locator('[data-zk="ai-model-dialog"]') })
  await page.locator('#aim-model').fill(MODEL)
  await page.locator('[data-action="ai-model-dialog-test"]').click()
  const result = modelDialog.locator('[data-zk="ai-test-result"]')
  await expect(result).toHaveAttribute('data-ok', 'true', { timeout: 30_000 })
  await expect(result).toContainText('连接成功')
  await expect(result).toContainText('pong')
  await page.locator('[data-action="ai-model-dialog-save"]').click()
  const asked = await confirm
    .waitFor({ state: 'visible', timeout: 5_000 })
    .then(() => true)
    .catch(() => false)
  if (asked) await new ConfirmPanel(page, confirm).approve()
  await expect(modelDialog).toBeHidden({ timeout: 15_000 })

  // 保存后：已配置；默认渠道只显示 "密钥已设置"，页面中没有密钥明文
  await expect(root.locator('[data-zk="ai-channel"][data-default="true"]')).toContainText('密钥已设置')
  await expect(root.locator('[data-zk="ai-model-row"][data-default="true"]')).toContainText(MODEL)
  await expect(root.locator('[data-zk="kpi"]').nth(1)).toContainText('已配置')
  await expect(root.locator('[data-action="ai-save"]')).toBeDisabled()
  expect(await page.content()).not.toContain(FAKELLM_API_KEY)

  // AI 首页（"/" 进入，ADR-440）：配置 AI 后切到 "构建应用"，显示 "描述你需要的业务系统"
  await page.goto('/')
  await expect(page).toHaveURL(/\/assistant$/)
  await page.locator('[data-zk="home-mode"]').getByText('构建应用').click()
  await expect(page.getByRole('textbox', { name: '描述你需要的业务系统' })).toBeVisible({ timeout: 15_000 })
  // 已配置：不再提示 "去配置 AI 模型"
  await expect(page.locator('a[href="/admin/models"]').filter({ hasText: '去配置' })).toHaveCount(0)

  const reqs = (await (await fakellm('/_fakellm/requests')).json()) as Array<{ error?: string }> | null
  expect((reqs ?? []).flatMap((r) => (r.error ? [r.error] : []))).toEqual([])
  expect(errors, errors.join('\n')).toEqual([])
})
