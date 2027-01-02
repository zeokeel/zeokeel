// 助理回答按受限 Markdown 渲染（第 14.10、21.3.4、21.3.7 节，ADR-267）：标题、列表（嵌套 / 任务）、引用、表格、
// 代码块（复制）、站内 / 外部链接；原始 HTML 与 javascript: 链接按文字，图片不加载。1440 浅色 / 暗色、375、移动端 H5。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
)

async function shot(page: Page, name: string, fullPage = false) {
  if (!SHOTS) return
  await animationsSettled(page)
  await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

async function noHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
}

async function ask(page: Page) {
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('帮我格式化周报')
  await page.locator('[data-action="assistant-send"]').click()
  const answer = page.locator('[data-zk="chat-assistant"] [data-zk="markdown"]').last()
  await expect(answer.locator('h2')).toHaveText('本周销售周报')
  return answer
}

test('1440 浅色：助理回答渲染标题、列表、引用、表格、代码块与链接；HTML 与危险链接按文字 @mock', async ({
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
  let imageRequests = 0
  await page.route(/\/agent\/files\/mock-chart-token$/, async (route) => {
    imageRequests += 1
    await route.fulfill({ status: 200, contentType: 'image/png', body: PNG })
  })
  const answer = await ask(page)

  await expect(answer.locator('h3').first()).toHaveText('重点跟进')
  await expect(answer.locator('strong').first()).toHaveText('2 条')
  await expect(answer.locator('ol > li')).toHaveCount(2)
  await expect(answer.locator('ol > li').first().locator('ul > li')).toHaveText('下一步：约技术交流')
  await expect(answer.locator('input[type="checkbox"]')).toHaveCount(2)
  await expect(answer.locator('input[type="checkbox"]').first()).toBeChecked()
  await expect(answer.locator('input[type="checkbox"]').first()).toBeDisabled()
  await expect(answer.locator('blockquote')).toContainText('远航物流的合同将在月底到期')
  const table = answer.locator('[data-zk="answer-table"] table')
  await expect(table.locator('tbody tr')).toHaveCount(2)
  await expect(table.locator('tbody tr').first().locator('td').nth(2)).toHaveCSS('text-align', 'right')
  await expect(answer.locator('[data-zk="md-code"] pre')).toContainText('select customer, amount')
  await expect(answer.locator('[data-zk="md-code"] pre')).toHaveCSS('font-family', /mono|Consolas|Menlo/i)
  await expect(answer.locator('hr')).toHaveCount(1)
  // 外链新窗口、noopener；裸 URL 自动识别
  const ext = answer.locator('a[href="https://example.com/guide"]')
  await expect(ext).toHaveAttribute('target', '_blank')
  await expect(ext).toHaveAttribute('rel', 'noopener noreferrer')
  // 原始 HTML、javascript: 链接、图片
  await expect(answer).toContainText('<script>alert(1)</script>')
  await expect(answer.locator('script')).toHaveCount(0)
  await expect(answer.locator('a[href^="javascript"]')).toHaveCount(0)
  await expect(answer).toContainText('危险链接')
  await expect(answer.locator('img')).toHaveCount(0)
  await expect(answer.locator('a[href="https://example.com/a.png"]')).toContainText('图片：外部图片')
  // 外部图片受 CSP 限制只保留链接，不提供内联加载；同源图片按需加载，不在回答渲染时自动请求
  await expect(answer.locator('[data-action="md-image-toggle"]')).toHaveCount(1)
  await expect(answer.locator('a[href="https://example.com/a.png"]')).toContainText('图片：外部图片')
  expect(imageRequests).toBe(0)
  const imageToggle = answer.locator('[data-action="md-image-toggle"]')
  await expect(imageToggle).toContainText('显示图片')
  await imageToggle.click()
  const preview = answer.locator('[data-zk="md-image-preview"]')
  await expect(preview).toBeVisible()
  // 图片是 loading="lazy"，点击后浏览器异步发起请求；不能同步断言计数（慢机器上预览已可见但请求尚未发出）。
  await expect.poll(() => imageRequests, { timeout: 5000 }).toBe(1)
  await expect(preview).toHaveAttribute('src', '/agent/files/mock-chart-token')
  expect(await preview.getAttribute('referrerpolicy')).toBe('no-referrer')
  await expect(imageToggle).toContainText('收起图片')
  await imageToggle.click()
  await expect(preview).toHaveCount(0)
  // 结果与最后一段回复相同：只显示一次
  await expect(page.locator('[data-zk="chat-result"]')).toHaveCount(0)
  await shot(page, 'md-01-answer-1440', true)

  // 代码块 "复制"
  const copy = answer.locator('[data-action="md-code-copy"]')
  await copy.click()
  await expect(copy).toHaveText('已复制')
  expect(await page.evaluate(() => navigator.clipboard.readText())).toContain('select customer, amount')
  await answer.locator('[data-zk="md-code"]').scrollIntoViewIfNeeded()
  await shot(page, 'md-02-code-copied-1440')

  // 站内链接单页跳转
  await answer.locator('a[href="/a/crm/objects/opportunity"]').click()
  await expect(page).toHaveURL(/\/a\/crm\/objects\/opportunity$/)
})

test('暗色 1440 与 375：Markdown 回答配色正确，宽表格与代码块在气泡内横向滚动 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  const answer = await ask(page)
  // 暗色下代码块底色不是浅色
  const bg = await answer.locator('[data-zk="md-code"]').evaluate((el) => getComputedStyle(el).backgroundColor)
  const [r = 255, g = 255, b = 255] = (bg.match(/\d+/g) ?? []).map(Number)
  expect((r + g + b) / 3).toBeLessThan(100)
  await shot(page, 'md-03-answer-dark-1440', true)

  await page.setViewportSize({ width: 375, height: 812 })
  await noHorizontalScroll(page)
  const pre = answer.locator('[data-zk="md-code"] pre')
  const scrolls = await pre.evaluate((el) => el.scrollWidth > el.clientWidth)
  expect(scrolls).toBe(true)
  await answer.locator('[data-zk="answer-table"]').scrollIntoViewIfNeeded()
  await shot(page, 'md-04-answer-dark-375')
})

test('移动端 H5 375：助理回答同样按 Markdown 渲染 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/m/assistant/new')
  await page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])').fill('帮我格式化周报')
  await page.locator('[data-action="m-assistant-send"]').click()
  const answer = page.locator('.m-bubble [data-zk="markdown"]').first()
  await expect(answer.locator('h2')).toHaveText('本周销售周报')
  await expect(answer.locator('[data-zk="answer-table"] table')).toBeVisible()
  await expect(answer.locator('[data-zk="md-code"]')).toBeVisible()
  await expect(answer.locator('img')).toHaveCount(0)
  await expect(answer).toContainText('<script>alert(1)</script>')
  await noHorizontalScroll(page)
  await shot(page, 'md-05-mobile-h5-375', true)
})
