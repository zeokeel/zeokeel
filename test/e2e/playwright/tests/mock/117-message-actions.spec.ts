// 第六轮 r6msg：回答操作栏、编辑重发、自动标题与富渲染（第 21.3.4.5 节，ADR-331～334）。
// 员工：复制原文、赞 / 踩（原因 + 说明）、失败回滚提示、重新生成只在最后一轮、编辑后从这一轮重新开始（旧回答被替换）、
// 首轮结束后会话标题自动生成；代码块语言标签 + 复制 + 高亮、Mermaid 图（可看源码）、公式；深色模式；手机端操作栏。
// 管理员：/admin/assistant "回答反馈" 卡片（空态与有数据）。
import type { Page } from '@playwright/test'
import { installAdminAssistant } from '../../mock/adminAssistant.ts'
import { installAssistant } from '../../mock/assistant.ts'
import { ApiFailure } from '../../mock/backend.ts'
import { installFeedback } from '../../mock/messageActions.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

async function send(page: Page, text: string) {
  await page.locator('[data-zk="assistant-input"]').fill(text)
  await page.locator('[data-action="assistant-send"]').click()
}

test('员工：复制、赞踩（含原因）、重新生成、编辑重发、自动标题 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')

  await send(page, '帮我统计本周商机')
  const bars = page.locator('[data-zk="message-actions"]')
  await expect(bars).toHaveCount(1)
  const bar = bars.first()
  await expect(bar.locator('[data-zk="msg-duration"]')).toContainText('共')
  await shot(page, 'r6msg-01-action-bar')

  // 复制：Markdown 原文
  await bar.locator('[data-action="msg-copy"]').click()
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toContain('本周新增 2 条商机')

  // 赞 → 再点取消
  await bar.locator('[data-action="msg-up"]').click()
  await expect(bar.locator('[data-action="msg-up"]')).toHaveAttribute('aria-pressed', 'true')
  await expect.poll(() => backend.callsOf('platform.assistant.feedback.set').at(-1)?.args.rating).toBe('up')
  await bar.locator('[data-action="msg-up"]').click()
  await expect(bar.locator('[data-action="msg-up"]')).toHaveAttribute('aria-pressed', 'false')
  await expect.poll(() => backend.callsOf('platform.assistant.feedback.set').at(-1)?.args.rating).toBe('none')

  // 踩：先记下，再补原因与说明
  await bar.locator('[data-action="msg-down"]').click()
  const panel = page.locator('[data-zk="msg-downvote"]')
  await expect(panel).toBeVisible()
  await expect.poll(() => backend.callsOf('platform.assistant.feedback.set').at(-1)?.args.rating).toBe('down')
  await panel.locator('[data-reason="inaccurate"]').click()
  await panel.locator('[data-zk="msg-downvote-comment"]').fill('金额少算了一条')
  await shot(page, 'r6msg-02-downvote')
  await panel.locator('[data-action="msg-downvote-submit"]').click()
  await expect(panel).toHaveCount(0)
  await expect(page.locator('[data-zk="msg-feedback-thanks"]')).toBeVisible()
  const last = backend.callsOf('platform.assistant.feedback.set').at(-1)?.args
  expect(last).toMatchObject({ rating: 'down', reason: 'inaccurate', comment: '金额少算了一条' })

  // 失败：恢复原状并提示
  backend.on('platform.assistant.feedback.set', () => {
    throw new ApiFailure(503, 'unavailable', '服务暂时不可用')
  })
  await bar.locator('[data-action="msg-up"]').click()
  await expect(page.locator('.ant-message-notice')).toBeVisible()
  await expect(bar.locator('[data-action="msg-down"]')).toHaveAttribute('aria-pressed', 'true')

  // 自动标题：首轮结束后，侧栏会话标题不再是原话截断
  const row = page.locator('[data-zk="assistant-conversation-item"]').first()
  await expect(row).toContainText('统计本周商机', { timeout: 10_000 })
  await expect(row).not.toContainText('帮我统计本周商机')

  // 第二轮；只有最后一轮可以重新生成
  await send(page, '再看看上周的')
  await expect(bars).toHaveCount(2)
  await expect(bars.nth(0).locator('[data-action="msg-regenerate"]')).toHaveCount(0)
  await expect(bars.nth(1).locator('[data-action="msg-regenerate"]')).toBeVisible()
  await bars.nth(1).locator('[data-action="msg-regenerate"]').click()
  await expect.poll(() => backend.callsOf('platform.assistant.personal.chat').at(-1)?.args.replaceFrom).toBeTruthy()
  await expect(page.locator('[data-zk="chat-user"]')).toHaveCount(2)
  await expect(bars).toHaveCount(2)

  // 编辑第一轮：编辑框 → 发送 → 之后的对话被替换
  const firstUser = page.locator('[data-zk="chat-user"]').first()
  await firstUser.hover()
  await page.locator('[data-action="msg-edit"]').first().click()
  const editor = page.locator('[data-zk="msg-editor"]')
  await expect(editor).toBeVisible()
  await expect(editor).toContainText('之后的对话会被替换')
  await shot(page, 'r6msg-03-edit')
  await editor.locator('textarea').fill('帮我统计本月商机')
  await editor.locator('[data-action="msg-edit-send"]').click()
  await expect(editor).toHaveCount(0)
  await expect(page.locator('[data-zk="chat-user"]')).toHaveCount(1)
  await expect(page.locator('[data-zk="chat-user"]')).toHaveText('帮我统计本月商机')
  await expect(bars).toHaveCount(1)
  // 刷新后仍是替换后的对话
  await page.reload()
  await expect(page.locator('[data-zk="chat-user"]')).toHaveCount(1)
  await expect(page.locator('[data-zk="chat-user"]')).toHaveText('帮我统计本月商机')
})

test('编辑重发出错：任务进行中被拒绝时给出提示，编辑框保留 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await send(page, '帮我统计本周商机')
  await expect(page.locator('[data-zk="message-actions"]')).toHaveCount(1)
  backend.on('platform.assistant.personal.chat', () => {
    throw new ApiFailure(409, 'conflict', '还有进行中的任务，请先停止')
  })
  await page.locator('[data-zk="chat-user"]').first().hover()
  await page.locator('[data-action="msg-edit"]').first().click()
  await page.locator('[data-zk="msg-editor"] textarea').fill('改一下')
  await page.locator('[data-action="msg-edit-send"]').click()
  await expect(page.locator('.ant-message')).toContainText('还有进行中的任务，请先停止')
  await expect(page.locator('[data-zk="msg-editor"]')).toBeVisible()
  // 取消：回到原消息
  await page.locator('[data-action="msg-edit-cancel"]').click()
  await expect(page.locator('[data-zk="chat-user"]')).toHaveText('帮我统计本周商机')
})

test('富渲染：代码高亮 + 复制、Mermaid 图（可看源码）、公式；深色模式 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await send(page, '画一下报销的流程图与公式')
  const answer = page.locator('[data-zk="markdown"]').last()
  // 回答内标题降一级（## → h3），避免与页面标题抢层级
  await expect(answer.locator('h3')).toHaveText('审批流程说明')
  // 代码块：语言标签 + 复制 + 高亮
  const code = answer.locator('[data-zk="md-code"]')
  await expect(code.locator('[data-zk="md-code-lang"]')).toHaveText('js')
  await expect(code.locator('[data-action="md-code-copy"]')).toBeVisible()
  await expect(code.locator('[data-tok="kw"]').first()).toHaveText('const')
  // Mermaid：懒加载后显示为图；可切换查看源码
  const diagram = answer.locator('[data-zk="md-mermaid"]')
  await expect(diagram).toHaveAttribute('data-state', 'ready', { timeout: 15_000 })
  await expect(diagram.locator('[data-zk="md-mermaid-img"]')).toBeVisible()
  // 标签里的 ">" 不丢（"金额 > 5000?"）
  const svgSrc = decodeURIComponent((await diagram.locator('[data-zk="md-mermaid-img"]').getAttribute('src')) ?? '')
  expect(svgSrc).toMatch(/金额.*&gt;.*5000/s)
  await diagram.locator('[data-action="md-mermaid-toggle"]').click()
  await expect(diagram).toContainText('flowchart LR')
  await diagram.locator('[data-action="md-mermaid-toggle"]').click()
  // 公式：行内与块级
  await expect(answer.locator('[data-zk="md-math"]').first().locator('math')).toBeVisible({ timeout: 15_000 })
  await expect(answer.locator('[data-zk="md-math-block"] math')).toBeVisible()
  await shot(page, 'r6msg-04-rich-light')

  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  const dark = page.locator('[data-zk="markdown"]').last()
  await expect(dark.locator('[data-zk="md-mermaid"]')).toHaveAttribute('data-state', 'ready', { timeout: 15_000 })
  await dark.locator('[data-zk="md-mermaid"]').scrollIntoViewIfNeeded()
  await shot(page, 'r6msg-05-rich-dark')
})

test('手机端：回答下方有操作栏，可赞踩与复制 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/m/assistant/new')
  await page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])').fill('帮我统计本周商机')
  await page.locator('[data-action="m-assistant-send"]').click()
  const bar = page.locator('.m-message-actions [data-zk="message-actions"]')
  await expect(bar).toHaveCount(1)
  await expect(bar.locator('[data-action="msg-regenerate"]')).toBeVisible()
  await bar.locator('[data-action="msg-down"]').click()
  await expect(page.locator('[data-zk="msg-downvote"]')).toBeVisible()
  await shot(page, 'r6msg-06-mobile')
  await page.locator('[data-action="msg-downvote-skip"]').click()
  await expect(bar.locator('[data-action="msg-down"]')).toHaveAttribute('aria-pressed', 'true')
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
})

test('管理员：回答反馈卡片（空态 → 有数据）；员工看不到 @mock', async ({ page, backend, crm: _crm, loginAs }) => {
  installAdminAssistant(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/assistant')
  const card = page.locator('[data-zk="feedback-stats"]')
  await expect(card.locator('[data-zk="feedback-stats-empty"]')).toContainText('还没有员工评价过回答')

  const sales = [...backend.users.values()][0]
  installFeedback(backend, undefined, [
    { taskId: 'a', userId: sales?.id ?? '', conversationId: 'c', rating: 'up', updatedAt: '2026-12-15T01:00:00Z' },
    { taskId: 'b', userId: sales?.id ?? '', conversationId: 'c', rating: 'up', updatedAt: '2026-12-15T01:00:00Z' },
    { taskId: 'c', userId: sales?.id ?? '', conversationId: 'c', rating: 'up', updatedAt: '2026-12-15T01:00:00Z' },
    {
      taskId: 'd',
      userId: sales?.id ?? '',
      conversationId: 'c',
      rating: 'down',
      reason: 'inaccurate',
      comment: '金额少算了一条',
      updatedAt: '2026-12-15T02:00:00Z',
    },
  ])
  await page.reload()
  await expect(card.locator('[data-zk="feedback-rate"]')).toContainText('75%')
  await expect(card.locator('[data-zk="feedback-reason"]')).toContainText('不准确')
  await expect(card).toContainText('金额少算了一条')
  await card.scrollIntoViewIfNeeded()
  await shot(page, 'r6msg-07-admin-stats')

  await loginAs('sales1')
  await page.goto('/admin/assistant')
  await expect(page.locator('[data-zk="feedback-stats"]')).toHaveCount(0)
})
