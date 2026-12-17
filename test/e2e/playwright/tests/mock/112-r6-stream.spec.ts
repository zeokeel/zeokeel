// 第六轮流式呈现（第 21.3.4.2、21.3.4.6 节，ADR-323～326、367、368）：思考收进 "处理过程" 一行、平滑吐字与光标、思考态、停止生成（保留已生成内容并标注 "已停止"）、
// 智能滚动与 "回到底部"、输入框占位符与快捷键提示；手机端停止与不强制滚到底（B5）；深色模式。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (!SHOTS) return
  await animationsSettled(page)
  await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

const input = (page: Page) => page.locator('[data-zk="assistant-input"]')

test('员工 1440：思考过程 → 逐字输出带光标 → 停止后保留内容并标注已停止 @mock', async ({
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
  // 输入框：占位符不再塞操作提示；空输入时发送键为浅底
  await expect(input(page)).toHaveAttribute('placeholder', /^交代一件事/)
  await expect(input(page)).not.toHaveAttribute('placeholder', /Enter/)
  await input(page).fill('帮我写一份长报告')
  await page.locator('[data-action="assistant-send"]').click()

  // 发送后立刻有思考态：处理过程一行 "思考中…"（不是骨架方块 + 正在输入），思考原文默认不铺开（U2）
  const thinking = page.locator('[data-zk="chat-process"]')
  await expect(thinking).toHaveAttribute('data-status', 'thinking', { timeout: 5000 })
  await expect(thinking).toContainText(/思考中|已思考/) // 模拟思考约 1.2 秒，断言时可能已结束
  await expect(page.locator('[data-zk="process-thinking-body"]')).toHaveCount(0)
  await shot(page, 'r6stream-01-thinking-1440')

  // 正文开始：处理过程变为 "已思考 N 秒"，回答在外面逐字出现，末尾闪烁光标；发送键换成停止
  const answer = page.locator('[data-zk="chat-assistant"]')
  await expect(answer).toContainText('本周销售周报', { timeout: 8000 })
  await expect(thinking).toHaveAttribute('data-status', 'done')
  await expect(thinking).toContainText(/已思考/)
  await expect(answer).not.toContainText('先确认周报的范围')
  await expect(page.locator('[data-zk="process-thinking-body"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="chat-assistant-caret"]')).toBeVisible()
  // 吐字时光标随 Markdown 重渲染，取样可能落在刚被替换的节点上（计算样式为空）
  await expect(page.locator('[data-zk="chat-assistant-caret"]')).toHaveCSS('animation-name', 'zk-stream-blink')
  const stop = page.locator('[data-action="assistant-stop"]')
  await expect(stop).toBeVisible()
  await expect(page.locator('[data-action="assistant-send"]')).toHaveCount(0)
  await shot(page, 'r6stream-02-streaming-1440')

  // 停止：调用取消，保留已生成文字，标注已停止，光标消失，发送键回来
  await stop.click()
  await expect(page.locator('[data-zk="chat-stopped"]')).toHaveText('已停止')
  expect(backend.callsOf('platform.agent.task.cancel')).toHaveLength(1)
  await expect(page.locator('[data-zk="chat-assistant-caret"]')).toHaveCount(0)
  await expect(answer).toContainText('本周销售周报')
  const stoppedText = await answer.innerText()
  await page.waitForTimeout(1200)
  expect(await answer.innerText()).toBe(stoppedText) // 停止后不再吐字
  await expect(page.locator('[data-action="assistant-stop"]')).toHaveCount(0)
  await expect(page.locator('[data-action="assistant-send"]')).toBeVisible()
  await expect(page.locator('[data-zk="assistant-thinking"]')).toHaveCount(0)
  // 停止后回答末尾仍有操作栏，并多一个 "继续"（U5）
  await expect(page.locator('[data-action="msg-copy"]')).toBeVisible()
  await expect(page.locator('[data-action="msg-continue"]')).toBeVisible()
  await shot(page, 'r6stream-03-stopped-1440')

  // 点开处理过程，再点开思考看全文（每段思考有自己的用时；放在停止之后，吐字中操作较慢时不会错过停止）
  await thinking.locator('[data-action="assistant-process-toggle"]').click()
  const piece = thinking.locator('[data-zk="process-thinking"]')
  await expect(piece).toContainText(/思考/)
  await piece.locator('[data-action="process-thinking-toggle"]').click()
  await expect(page.locator('[data-zk="process-thinking-body"]')).toContainText('数据按负责人汇总后再给建议')

  // 刷新后（事件重放）仍是 "已停止"，没有残留光标
  await page.reload()
  await expect(page.locator('[data-zk="chat-stopped"]')).toBeVisible()
  await expect(page.locator('[data-zk="chat-assistant-caret"]')).toHaveCount(0)
})

test('员工：Esc 停止生成；思考结束后显示 "已思考 N 秒" 并正常结束 @mock', async ({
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
  await input(page).fill('帮我想一想选哪个方案')
  await input(page).press('Enter')
  await expect(page.locator('[data-zk="chat-assistant"]')).toContainText('两周内可以上线', { timeout: 10_000 })
  await expect(page.locator('[data-zk="chat-process"]')).toContainText(/已思考 \d+ 秒/)
  await expect(page.locator('[data-zk="chat-stopped"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="chat-assistant-caret"]')).toHaveCount(0)

  // 第二轮：生成中在空输入框按 Esc 停止
  await input(page).fill('再写一份长报告')
  await input(page).press('Enter')
  await expect(page.locator('[data-action="assistant-stop"]')).toBeVisible()
  // 等这一轮回复真正开始（思考中）再停：回复出现前就停只会留一行任务级 "已停止。"，不是本用例要看的回复末尾标注
  await expect(page.locator('[data-zk="chat-process"]').last()).toHaveAttribute('data-status', 'thinking', {
    timeout: 5000,
  })
  // 生成中输入框有文字：发送键与停止键并列
  await input(page).fill('补充')
  await expect(page.locator('[data-action="assistant-send"]')).toBeVisible()
  await expect(page.locator('[data-action="assistant-stop"]')).toBeVisible()
  await input(page).fill('')
  await input(page).focus()
  await page.keyboard.press('Escape')
  await expect(page.locator('[data-zk="chat-stopped"]')).toBeVisible()
  expect(backend.callsOf('platform.agent.task.cancel')).toHaveLength(1)
})

test('智能滚动：上翻后不强制跟随，出现 "回到底部"，点击回到最新 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 560 })
  await loginAs('sales1')
  await page.goto('/assistant')
  for (const q of ['帮我看看本周的商机', '再看看本周的商机']) {
    await input(page).fill(q)
    await input(page).press('Enter')
    await expect(page.locator('[data-action="assistant-stop"]')).toHaveCount(0, { timeout: 10_000 })
  }
  await input(page).fill('写一份长报告')
  await input(page).press('Enter')
  await expect(page.locator('[data-zk="chat-assistant"]').last()).toContainText('本周销售周报', { timeout: 8000 })
  const scroller = page.locator('[data-zk="assistant-scroll"]')
  await scroller.evaluate((el) => {
    el.scrollTop = 0
  })
  await expect(page.locator('[data-action="assistant-to-bottom"]')).toBeVisible()
  const top = await scroller.evaluate((el) => el.scrollTop)
  await page.waitForTimeout(1000)
  expect(await scroller.evaluate((el) => el.scrollTop)).toBe(top) // 没有被拉回底部
  await expect(page.locator('[data-action="assistant-to-bottom"]')).toHaveAttribute('data-new', 'true')
  await shot(page, 'r6stream-04-jump-to-bottom-1440')
  await page.locator('[data-action="assistant-to-bottom"]').click()
  await expect(page.locator('[data-action="assistant-to-bottom"]')).toHaveCount(0)
  await expect.poll(() => scroller.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThan(80)
})

test('停止失败给出业务提示（服务端出错） @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await input(page).fill('帮我写一份长报告')
  await input(page).press('Enter')
  await expect(page.locator('[data-action="assistant-stop"]')).toBeVisible()
  await page.route(/\/api\/call\/platform\.agent\.task\.cancel$/, (route) =>
    route.fulfill({
      status: 503,
      contentType: 'application/json',
      body: JSON.stringify({ code: 'unavailable', message: '服务暂时不可用', retryable: true }),
    }),
  )
  await page.locator('[data-action="assistant-stop"]').click()
  await expect(page.locator('.ant-message')).toContainText('没能停止，请稍后再试')
  await expect(page.locator('[data-action="assistant-stop"]')).toBeEnabled()
  await page.unroute(/\/api\/call\/platform\.agent\.task\.cancel$/)
  await page.locator('[data-action="assistant-stop"]').click()
  await expect(page.locator('[data-zk="chat-stopped"]')).toBeVisible()
})

test('管理员在应用内 "问助理" 抽屉同样可停止；深色模式 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/assistant')
  await input(page).fill('帮我写一份长报告')
  await input(page).press('Enter')
  await expect(page.locator('[data-zk="chat-process"]')).toBeVisible({ timeout: 5000 })
  await expect(page.locator('[data-zk="chat-assistant-caret"]')).toBeVisible({ timeout: 8000 })
  await shot(page, 'r6stream-05-streaming-dark-1440')
  await page.locator('[data-action="assistant-stop"]').click()
  await expect(page.locator('[data-zk="chat-stopped"]')).toBeVisible()
  await shot(page, 'r6stream-06-stopped-dark-1440')
})

test('手机端：思考态、停止、上翻不被拉回并可回到底部（B5） @mock', async ({ page, context, backend, loginAs }) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 375, height: 760 })
  await loginAs('sales1')
  await page.goto('/m/assistant/new')
  const box = page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])')
  await box.fill('帮我看看本周的商机')
  await page.locator('[data-action="m-assistant-send"]').click()
  await expect(page.locator('[data-zk="m-chat-entry"]').last()).toContainText('本周新增 2 条商机', { timeout: 10_000 })
  await box.fill('帮我写一份长报告')
  await page.locator('[data-action="m-assistant-send"]').click()
  await expect(page.locator('[data-zk="m-chat-process"]').last()).toBeVisible({ timeout: 5000 })
  await expect(page.locator('.m-stream-caret')).toBeVisible({ timeout: 8000 })
  await shot(page, 'r6stream-07-mobile-streaming-375')
  await page.evaluate(() => window.scrollTo(0, 0))
  await expect(page.locator('[data-action="m-assistant-to-bottom"]')).toBeVisible()
  await page.waitForTimeout(800)
  expect(await page.evaluate(() => window.scrollY)).toBe(0)
  await shot(page, 'r6stream-08-mobile-jump-375')
  await page.locator('[data-action="m-assistant-stop"]').click()
  await expect(page.locator('[data-zk="m-chat-stopped"]')).toHaveText('已停止')
  await expect(page.locator('[data-action="m-assistant-stop"]')).toHaveCount(0)
  await page.locator('[data-action="m-assistant-to-bottom"]').click()
  await expect
    .poll(() => page.evaluate(() => window.innerHeight + window.scrollY - document.documentElement.scrollHeight))
    .toBeGreaterThan(-80)
  await shot(page, 'r6stream-09-mobile-stopped-375')
})
