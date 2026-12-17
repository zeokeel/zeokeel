// 普通员工 AI 工作台旅程（真实后端，第 21.3 节，ADR-203～208、220～224）：
// 登录落地 AI 首页 → 交代一件事（假模型回复）→ 地址带会话 ID，刷新不丢 → 我的文件 → 应用里 "问助理" → 375 宽度；
// 工作台已取消（ADR-440）：管理员同样落地 AI 首页，旧地址跳转过去。截图写到 ZEOKEEL_E2E_SHOTS_DIR（默认测试输出目录）。

import { join } from 'node:path'
import type { Page } from '@playwright/test'
import { FAKELLM_API_KEY } from '../../support/global-setup.ts'
import { expect, PASSWORDS, realTest as test } from '../../support/real.ts'
import { expectFullyVisible } from '../../support/visible.ts'

const shot = (page: Page, name: string) =>
  page.screenshot({ path: join(process.env.ZEOKEEL_E2E_SHOTS_DIR ?? test.info().outputDir, `${name}.png`) })

function watchErrors(page: Page): string[] {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.message))
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })
  return errors
}

async function fakellm(path: string, init?: RequestInit): Promise<Response> {
  const base = process.env.ZEOKEEL_E2E_FAKELLM_URL
  if (!base) throw new Error('未启动 fakellm')
  return fetch(`${base}${path}`, init)
}

test('员工旅程：落地助理 → 交代一件事 → 刷新不丢 → 我的文件 → 应用里问助理 → 375 @real', async ({
  page,
  world,
  loginAs,
}) => {
  test.skip(!process.env.ZEOKEEL_E2E_FAKELLM_URL, '没有 fakellm（需要 globalSetup 启动的部署）')
  test.setTimeout(180_000)
  // 模型接入指向 fakellm（平台管理员在测试库内完成人工确认）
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
        { name: 'weekly', match: '本周商机', turns: [{ text: '本周新增 1 条商机：甲公司扩容，预计 80 万元。' }] },
      ],
    }),
  })

  const errors = watchErrors(page)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1', PASSWORDS.sales1)
  await page.goto('/')
  await expect(page).toHaveURL(/\/assistant$/, { timeout: 20_000 })
  await expect(page.locator('[data-zk="assistant-empty"]')).toBeVisible()
  // AI 首页（ADR-440、441）：全站一套 AI 外壳，问候 + 输入框 + 待办（大数字或一行轻提示）；员工没有构建入口
  await expect(page.locator('[data-zk="ai-shell"]')).toBeVisible()
  await expect(page.locator('[data-zk="console-shell"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="ai-greeting"]')).toBeVisible()
  await expect(page.locator('[data-zk="home-todo"]')).toBeVisible()
  await expect(page.locator('[data-zk="home-mode"]')).toHaveCount(0)
  await shot(page, 'real-employee-01-home')
  // 应用在左侧栏 "应用（N）"，点开九宫格弹层（ADR-424）
  await expect(page.locator('[data-zk="ai-rail-apps"]')).toBeVisible()
  await page.locator('[data-action="ai-rail-apps-open"]').click()
  await expect(page.locator('[data-zk="ai-rail-app"]').first()).toBeVisible()
  await shot(page, 'real-employee-01b-apps')
  await page.locator('[data-action="ai-rail-apps-open"]').click()
  await expect(page.locator('[data-zk="ai-rail-apps-panel"]')).toBeHidden()

  await page.locator('[data-zk="assistant-input"]').fill('帮我汇总本周商机')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page).toHaveURL(/\/assistant\/c\/[^/]+$/)
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('甲公司扩容', { timeout: 60_000 })
  await expect(page.locator('[data-zk="assistant-conversation-row"]').first()).toBeVisible()
  await expect(page.locator('body')).not.toContainText(/platform\.[a-z]+\.[a-z]/)
  await shot(page, 'real-employee-02-chat')

  await page.reload()
  await expect(page.locator('[data-zk="chat-user"]').first()).toHaveText('帮我汇总本周商机')
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('甲公司扩容')
  await shot(page, 'real-employee-03-after-reload')

  await page.locator('[data-action="assistant-files-link"]').click()
  await expect(page.locator('[data-zk="assistant-files-page"]')).toBeVisible()
  await shot(page, 'real-employee-04-files')

  await page.goto('/a/crm/objects/opportunity')
  const ask = page.locator('[data-action="ask-assistant"]')
  await expect(ask).toBeVisible({ timeout: 20_000 })
  await ask.click()
  await expect(page.locator('[data-zk="ask-assistant-chip"][data-key="object"]')).toBeVisible()
  // 等抽屉滑入结束再判断与截图（动画中的截图曾被误读为内容被截断）
  const drawer = page.locator('[data-zk="ask-assistant-drawer"]')
  await expectFullyVisible(page, drawer.locator('[data-zk="assistant-input"]'), drawer)
  await shot(page, 'real-employee-05-site-ask')

  await page.setViewportSize({ width: 375, height: 812 })
  await page.goto('/assistant')
  await expect(page.locator('[data-action^="sider-"]')).toBeVisible()
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
  await shot(page, 'real-employee-06-375')
  expect(errors).toEqual([])
})

test('管理员同样落地 AI 首页，旧工作台地址跳转过去（ADR-440）@real', async ({ page, world }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.context().addCookies(await world.admin.cookies())
  await page.goto('/')
  await expect(page).toHaveURL(/\/assistant$/, { timeout: 20_000 })
  await expect(page.locator('[data-zk="ai-greeting"]')).toBeVisible({ timeout: 20_000 })
  // 有构建权限：输入框上方有 "对话 / 构建应用" 切换；不再有原工作台页面
  await expect(page.locator('[data-zk="home-mode"]')).toBeVisible()
  await expect(page.locator('[data-page="workbench"]')).toHaveCount(0)
  await shot(page, 'real-admin-01-ai-home')
  for (const old of ['/workbench', '/?view=workbench']) {
    await page.goto(old)
    await expect(page).toHaveURL(/\/assistant$/, { timeout: 20_000 })
  }
})
